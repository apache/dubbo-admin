/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements.  See the NOTICE file distributed with
 * this work for additional information regarding copyright ownership.
 * The ASF licenses this file to You under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with
 * the License.  You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package subscriber

import (
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"github.com/duke-git/lancet/v2/maputil"
	"k8s.io/client-go/tools/cache"

	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	"github.com/apache/dubbo-admin/pkg/core/events"
	"github.com/apache/dubbo-admin/pkg/core/logger"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store"
	"github.com/apache/dubbo-admin/pkg/core/store/index"
)

type NacosServiceEventSubscriber struct {
	emitter     events.Emitter
	storeRouter store.Router
}

func NewNacosServiceEventSubscriber(eventEmitter events.Emitter, storeRouter store.Router) *NacosServiceEventSubscriber {
	return &NacosServiceEventSubscriber{
		emitter:     eventEmitter,
		storeRouter: storeRouter,
	}
}

func (n *NacosServiceEventSubscriber) ResourceKind() coremodel.ResourceKind {
	return meshresource.NacosServiceKind
}

func (n *NacosServiceEventSubscriber) Name() string {
	return "Nacos2Discovery-" + n.ResourceKind().ToString()
}

func (n *NacosServiceEventSubscriber) AsyncEnabled() bool {
	return true
}

func (n NacosServiceEventSubscriber) ProcessEvent(event events.Event) error {
	n.emitter = events.DerivedEmitter(event, n.emitter)
	newObj, ok := event.NewObj().(*meshresource.NacosServiceResource)
	if !ok && event.NewObj() != nil {
		return bizerror.NewAssertionError(reflect.TypeOf(newObj), event.NewObj())
	}
	oldObj, ok := event.OldObj().(*meshresource.NacosServiceResource)
	if !ok && event.OldObj() != nil {
		return bizerror.NewAssertionError(reflect.TypeOf(oldObj), event.OldObj())
	}
	var processErr error
	switch event.Type() {
	case cache.Added, cache.Updated, cache.Replaced, cache.Sync:
		if newObj == nil {
			errStr := "process nacos service upsert event, but new obj is nil, skipped processing"
			logger.Errorf(errStr)
			return bizerror.New(bizerror.EventError, errStr)
		}
		processErr = n.processUpsert(oldObj, newObj, event.Type())
	case cache.Deleted:
		if oldObj == nil {
			errStr := "process nacos service delete event, but old obj is nil, skipped processing"
			logger.Errorf(errStr)
			return bizerror.New(bizerror.EventError, errStr)
		}
		processErr = n.processDelete(oldObj, event.Type())
	}
	if processErr != nil {
		logger.Errorf("process nacos service event failed, cause: %s, event: %s", processErr.Error(), event.String())
		return processErr
	}
	logger.Infof("process nacos service event successfully, event: %s", event.String())
	return nil
}

func (n *NacosServiceEventSubscriber) processUpsert(
	oldServiceRes *meshresource.NacosServiceResource,
	serviceRes *meshresource.NacosServiceResource,
	eventType cache.DeltaType,
) error {
	providerRe := regexp.MustCompile(`^providers:[\w.]+(?::[\w.]*:|::[\w.]*)?$`)
	consumerRe := regexp.MustCompile(`^consumers:[\w.]+(?::[\w.]*:|::[\w.]*)?$`)
	if providerRe.MatchString(serviceRes.Name) {
		logger.Infof("interface-level service ignored, service name: %s", serviceRes.Name)
		return nil
	}
	if consumerRe.MatchString(serviceRes.Name) {
		return n.processConsumerMetadataUpsert(oldServiceRes, serviceRes, eventType)
	}
	return n.processRPCInstanceUpsert(oldServiceRes, serviceRes, eventType)

}

func (n *NacosServiceEventSubscriber) processConsumerMetadataUpsert(
	oldServiceRes *meshresource.NacosServiceResource,
	serviceRes *meshresource.NacosServiceResource,
	eventType cache.DeltaType,
) error {
	serviceName, err := parseServiceName(serviceRes.Name)
	if err != nil {
		return bizerror.Wrap(err, bizerror.UnknownError, "parse service name error, raw nacos service is"+serviceRes.String())
	}
	newConsumers := buildNacosConsumerMap(serviceRes)
	st, err := n.storeRouter.ResourceKindRoute(meshresource.ServiceConsumerMetadataKind)
	if err != nil {
		logger.Errorf("process service consumer metadata upsert event, but cannot route to service consumer metadata resource, cause: %v", err)
		return err
	}
	resources, err := st.ListByIndexes([]index.IndexCondition{
		{IndexName: index.ByMeshIndex, Value: serviceRes.Mesh, Operator: index.Equals},
		{IndexName: index.ByServiceConsumerServiceName, Value: serviceName, Operator: index.Equals},
	})
	if err != nil {
		logger.Errorf("process service consumer metadata upsert event, but cannot list service consumer metadata resource of %s, cause: %v", serviceRes.Name, err)
		return err
	}
	oldConsumers := make(map[string]*meshresource.ServiceConsumerMetadataResource)
	for _, res := range resources {
		oldConsumer, ok := res.(*meshresource.ServiceConsumerMetadataResource)
		if !ok {
			return bizerror.NewAssertionError(meshresource.ServiceConsumerMetadataKind, reflect.TypeOf(res).Name())
		}
		oldConsumers[oldConsumer.ResourceKey()] = oldConsumer
	}
	if err := reconcileNacosResources(n.emitter, st, oldConsumers, newConsumers); err != nil {
		return err
	}
	n.recordNacosConsumerEvents(oldServiceRes, serviceRes, eventType, serviceName)
	return nil
}

// Retry individual initial writes so a partial batch never replays completed
// changes. For live updates, continue processing the other entries on error.
func reconcileNacosResources[T coremodel.Resource](emitter events.Emitter, st store.ResourceStore, old, current map[string]T) error {
	err := deleteNacosResources(emitter, st, maputil.Values(maputil.Minus(old, current)))
	for key, item := range current {
		previous, exists := old[key]
		write := st.Add
		event := events.NewResourceChangedEvent(cache.Added, nil, item)
		if exists {
			write = st.Update
			event = events.NewResourceChangedEvent(cache.Updated, previous, item)
		}
		if writeErr := events.RetryInitialWrite(emitter, func() error { return write(item) }); writeErr != nil {
			err = errors.Join(err, writeErr)
			continue
		}
		emitter.Send(event)
	}
	return err
}

func deleteNacosResources[T coremodel.Resource](emitter events.Emitter, st store.ResourceStore, items []T) error {
	var err error
	for _, item := range items {
		if writeErr := events.RetryInitialWrite(emitter, func() error { return st.Delete(item) }); writeErr != nil {
			err = errors.Join(err, writeErr)
			continue
		}
		emitter.Send(events.NewResourceChangedEvent(cache.Deleted, item, nil))
	}
	return err
}

func parseServiceName(s string) (string, error) {
	const prefix = "consumers:"
	if !strings.HasPrefix(s, prefix) {
		return "", fmt.Errorf("invalid prefix")
	}

	parts := strings.SplitN(s[len(prefix):], ":", 3)

	if len(parts) < 1 {
		return "", fmt.Errorf("invalid format")
	}

	return parts[0], nil
}

func (n *NacosServiceEventSubscriber) processRPCInstanceUpsert(
	oldServiceRes *meshresource.NacosServiceResource,
	serviceRes *meshresource.NacosServiceResource,
	eventType cache.DeltaType,
) error {
	newInstances := buildNacosRPCInstanceMap(serviceRes)
	st, err := n.storeRouter.ResourceKindRoute(meshresource.RPCInstanceKind)
	if err != nil {
		logger.Errorf("process rpc instance upsert event, but cannot route to rpc instance resource, cause: %v", err)
		return err
	}
	resources, err := st.ListByIndexes([]index.IndexCondition{
		{IndexName: index.ByMeshIndex, Value: serviceRes.Mesh, Operator: index.Equals},
		{IndexName: index.ByRPCInstanceAppName, Value: serviceRes.Name, Operator: index.Equals},
	})
	if err != nil {
		logger.Errorf("process rpc instance upsert event, but cannot list rpc instance resource of %s, cause: %v", serviceRes.Name, err)
		return err
	}
	oldInstances := make(map[string]*meshresource.RPCInstanceResource)
	for _, res := range resources {
		oldInstance, ok := res.(*meshresource.RPCInstanceResource)
		if !ok {
			return bizerror.NewAssertionError(meshresource.RPCInstanceKind, reflect.TypeOf(res).Name())
		}
		oldInstances[oldInstance.ResourceKey()] = oldInstance
	}
	if err := reconcileNacosResources(n.emitter, st, oldInstances, newInstances); err != nil {
		return err
	}
	n.recordNacosInstanceEvents(oldServiceRes, serviceRes, eventType)
	return nil
}

func (n *NacosServiceEventSubscriber) processDelete(serviceRes *meshresource.NacosServiceResource, eventType cache.DeltaType) error {
	providerRe := regexp.MustCompile(`^providers:[\w.]+(?::[\w.]*:|::[\w.]*)?$`)
	consumerRe := regexp.MustCompile(`^consumers:[\w.]+(?::[\w.]*:|::[\w.]*)?$`)
	if providerRe.MatchString(serviceRes.Name) {
		logger.Infof("interface-level service ignored, service name: %s", serviceRes.Name)
		return nil
	}
	if consumerRe.MatchString(serviceRes.Name) {
		return n.processServiceConsumerDelete(serviceRes, eventType)
	}
	return n.processRPCInstanceDelete(serviceRes, eventType)
}

func (n *NacosServiceEventSubscriber) processServiceConsumerDelete(serviceRes *meshresource.NacosServiceResource, eventType cache.DeltaType) error {
	st, err := n.storeRouter.ResourceKindRoute(meshresource.ServiceConsumerMetadataKind)
	if err != nil {
		logger.Errorf("process service consumer delete event, but cannot route to service consumer metadata resource, cause: %v", err)
		return err
	}
	serviceName, parseErr := parseServiceName(serviceRes.Name)
	if parseErr != nil {
		return bizerror.Wrap(parseErr, bizerror.UnknownError, "parse service name error, raw nacos service is"+serviceRes.String())
	}
	resources, err := st.ListByIndexes([]index.IndexCondition{
		{IndexName: index.ByMeshIndex, Value: serviceRes.Mesh, Operator: index.Equals},
		{IndexName: index.ByServiceConsumerServiceName, Value: serviceName, Operator: index.Equals},
	})
	if err != nil {
		logger.Errorf("process service consumer delete event, but cannot list service consumer metadata resource of %s, cause: %v", serviceRes.Name, err)
		return err
	}
	if err := deleteNacosResources(n.emitter, st, resources); err != nil {
		return err
	}
	n.recordNacosConsumerEvents(serviceRes, nil, eventType, serviceName)
	return nil
}

func (n *NacosServiceEventSubscriber) processRPCInstanceDelete(serviceRes *meshresource.NacosServiceResource, eventType cache.DeltaType) error {
	st, err := n.storeRouter.ResourceKindRoute(meshresource.RPCInstanceKind)
	if err != nil {
		logger.Errorf("process rpc instance delete event, but cannot route to rpc instance resource, cause: %v", err)
		return err
	}
	resources, err := st.ListByIndexes([]index.IndexCondition{
		{IndexName: index.ByMeshIndex, Value: serviceRes.Mesh, Operator: index.Equals},
		{IndexName: index.ByRPCInstanceAppName, Value: serviceRes.Name, Operator: index.Equals},
	})
	if err != nil {
		logger.Errorf("process rpc instance delete event, but cannot list rpc instance resource of %s, cause: %v", serviceRes.Name, err)
		return err
	}
	if err := deleteNacosResources(n.emitter, st, resources); err != nil {
		return err
	}
	n.recordNacosInstanceEvents(serviceRes, nil, eventType)
	return nil
}

func (n *NacosServiceEventSubscriber) recordNacosInstanceEvents(
	oldServiceRes *meshresource.NacosServiceResource,
	newServiceRes *meshresource.NacosServiceResource,
	eventType cache.DeltaType,
) {
	if eventType != cache.Added && eventType != cache.Updated && eventType != cache.Deleted {
		return
	}

	oldInstances := buildNacosRPCInstanceMap(oldServiceRes)
	newInstances := buildNacosRPCInstanceMap(newServiceRes)

	for key, item := range maputil.Minus(oldInstances, newInstances) {
		RecordRegistryEvent(n.storeRouter, RegistryEventInput{
			Mesh:         item.Mesh,
			Source:       "Nacos",
			SourceType:   "nacos",
			Category:     "registry",
			Action:       "deregistered",
			Message:      fmt.Sprintf("Nacos instance deregistered: %s (%s:%d)", item.Spec.Name, item.Spec.Ip, item.Spec.Port),
			AppName:      item.Spec.AppName,
			InstanceName: item.Spec.Name,
			InstanceIP:   item.Spec.Ip,
		})
		delete(oldInstances, key)
	}

	for _, item := range maputil.Values(maputil.Minus(newInstances, oldInstances)) {
		RecordRegistryEvent(n.storeRouter, RegistryEventInput{
			Mesh:         item.Mesh,
			Source:       "Nacos",
			SourceType:   "nacos",
			Category:     "registry",
			Action:       "registered",
			Message:      fmt.Sprintf("Nacos instance registered: %s (%s:%d)", item.Spec.Name, item.Spec.Ip, item.Spec.Port),
			AppName:      item.Spec.AppName,
			InstanceName: item.Spec.Name,
			InstanceIP:   item.Spec.Ip,
		})
	}

	for key, newItem := range newInstances {
		oldItem, exists := oldInstances[key]
		if !exists || oldItem == nil || oldItem.Spec == nil || newItem.Spec == nil {
			continue
		}
		if reflect.DeepEqual(oldItem.Spec, newItem.Spec) {
			continue
		}
		RecordRegistryEvent(n.storeRouter, RegistryEventInput{
			Mesh:         newItem.Mesh,
			Source:       "Nacos",
			SourceType:   "nacos",
			Category:     "registry",
			Action:       "updated",
			Message:      fmt.Sprintf("Nacos instance metadata updated: %s (%s:%d)", newItem.Spec.Name, newItem.Spec.Ip, newItem.Spec.Port),
			AppName:      newItem.Spec.AppName,
			InstanceName: newItem.Spec.Name,
			InstanceIP:   newItem.Spec.Ip,
		})
	}
}

func (n *NacosServiceEventSubscriber) recordNacosConsumerEvents(
	oldServiceRes *meshresource.NacosServiceResource,
	newServiceRes *meshresource.NacosServiceResource,
	eventType cache.DeltaType,
	serviceName string,
) {
	if eventType != cache.Added && eventType != cache.Updated && eventType != cache.Deleted {
		return
	}

	oldConsumers := buildNacosConsumerMap(oldServiceRes)
	newConsumers := buildNacosConsumerMap(newServiceRes)

	for key, item := range maputil.Minus(oldConsumers, newConsumers) {
		RecordRegistryEvent(n.storeRouter, RegistryEventInput{
			Mesh:        item.Mesh,
			Source:      "Nacos",
			SourceType:  "nacos",
			Category:    "metadata",
			Action:      "consumer-removed",
			Message:     fmt.Sprintf("Nacos consumer metadata removed: %s -> %s", item.Spec.ConsumerAppName, serviceName),
			AppName:     item.Spec.ConsumerAppName,
			ServiceName: serviceName,
		})
		delete(oldConsumers, key)
	}

	for _, item := range maputil.Values(maputil.Minus(newConsumers, oldConsumers)) {
		RecordRegistryEvent(n.storeRouter, RegistryEventInput{
			Mesh:        item.Mesh,
			Source:      "Nacos",
			SourceType:  "nacos",
			Category:    "metadata",
			Action:      "consumer-added",
			Message:     fmt.Sprintf("Nacos consumer metadata added: %s -> %s", item.Spec.ConsumerAppName, serviceName),
			AppName:     item.Spec.ConsumerAppName,
			ServiceName: serviceName,
		})
	}

	for key, newItem := range newConsumers {
		oldItem, exists := oldConsumers[key]
		if !exists || oldItem == nil || oldItem.Spec == nil || newItem.Spec == nil {
			continue
		}
		if reflect.DeepEqual(oldItem.Spec, newItem.Spec) {
			continue
		}
		RecordRegistryEvent(n.storeRouter, RegistryEventInput{
			Mesh:        newItem.Mesh,
			Source:      "Nacos",
			SourceType:  "nacos",
			Category:    "metadata",
			Action:      "consumer-updated",
			Message:     fmt.Sprintf("Nacos consumer metadata updated: %s -> %s", newItem.Spec.ConsumerAppName, serviceName),
			AppName:     newItem.Spec.ConsumerAppName,
			ServiceName: serviceName,
		})
	}
}

func buildNacosRPCInstanceMap(serviceRes *meshresource.NacosServiceResource) map[string]*meshresource.RPCInstanceResource {
	result := make(map[string]*meshresource.RPCInstanceResource)
	if serviceRes == nil || serviceRes.Spec == nil {
		return result
	}
	for _, item := range serviceRes.Spec.Instances {
		res := meshresource.ToRPCInstance(serviceRes.Mesh, serviceRes.Name, item.Ip, item.Port, item.Metadata)
		result[res.ResourceKey()] = res
	}
	return result
}

func buildNacosConsumerMap(serviceRes *meshresource.NacosServiceResource) map[string]*meshresource.ServiceConsumerMetadataResource {
	result := make(map[string]*meshresource.ServiceConsumerMetadataResource)
	if serviceRes == nil || serviceRes.Spec == nil {
		return result
	}
	for _, item := range serviceRes.Spec.Instances {
		res := meshresource.ToServiceConsumerMetadataByMap(item.Metadata, serviceRes.Mesh)
		if res == nil {
			continue
		}
		result[res.ResourceKey()] = res
	}
	return result
}
