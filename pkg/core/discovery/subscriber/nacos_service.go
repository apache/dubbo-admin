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
	"strings"

	"github.com/duke-git/lancet/v2/maputil"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/util/retry"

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

func (n *NacosServiceEventSubscriber) ProcessEvent(event events.Event) error {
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
	if strings.HasPrefix(serviceRes.Name, "providers:") {
		logger.Infof("interface-level service ignored, service name: %s", serviceRes.Name)
		return nil
	}
	if strings.HasPrefix(serviceRes.Name, "consumers:") {
		return n.processConsumerMetadata(oldServiceRes, serviceRes, eventType)
	}
	return n.syncRPCInstances(oldServiceRes, serviceRes, eventType)
}

func (n *NacosServiceEventSubscriber) processConsumerMetadata(old, current *meshresource.NacosServiceResource, eventType cache.DeltaType) error {
	service := current
	if service == nil {
		service = old
	}
	name, suffix, _ := strings.Cut(strings.TrimPrefix(service.Name, "consumers:"), ":")
	version, group, _ := strings.Cut(suffix, ":")
	if name == "" {
		return fmt.Errorf("missing consumer interface in %q", service.Name)
	}
	st, err := n.storeRouter.ResourceKindRoute(meshresource.ServiceConsumerMetadataKind)
	if err != nil {
		return err
	}
	rows, err := st.ListByIndexes([]index.IndexCondition{
		{IndexName: index.ByMeshIndex, Value: service.Mesh, Operator: index.Equals},
		{IndexName: index.ByServiceConsumerServiceName, Value: name, Operator: index.Equals},
	})
	if err != nil {
		return err
	}
	desired := buildNacosConsumerMap(current)
	var failures []error
	for _, row := range rows {
		prev, ok := row.(*meshresource.ServiceConsumerMetadataResource)
		if !ok {
			return bizerror.NewAssertionError(meshresource.ServiceConsumerMetadataKind, reflect.TypeOf(row).Name())
		}
		if prev.Mesh != service.Mesh || prev.Spec.GetVersion() != version || prev.Spec.GetGroup() != group {
			continue
		}
		key := prev.ResourceKey()
		if next := desired[key]; next != nil {
			delete(desired, key)
			if eventType == cache.Sync && coremodel.Equal(prev.Spec, next.Spec) {
				// The metadata may have been saved before the application write failed.
				n.emitter.Send(events.NewResourceChangedEvent(cache.Sync, prev, prev))
				continue
			}
			if err := st.Update(next); err != nil {
				failures = append(failures, err)
				continue
			}
			n.emitter.Send(events.NewResourceChangedEvent(cache.Updated, prev, next))
			continue
		}
		err := st.Delete(prev)
		// There is no next poll for a removed subscription.
		if err != nil && eventType == cache.Deleted {
			err = st.Delete(prev)
		}
		if err != nil {
			failures = append(failures, err)
			continue
		}
		n.emitter.Send(events.NewResourceChangedEvent(cache.Deleted, prev, nil))
		if eventType == cache.Deleted || eventType == cache.Updated {
			RecordRegistryEvent(n.storeRouter, RegistryEventInput{
				Mesh:        prev.Mesh,
				Source:      "Nacos",
				SourceType:  "nacos",
				Category:    "metadata",
				Action:      "consumer-removed",
				Message:     fmt.Sprintf("Nacos consumer metadata removed: %s -> %s", prev.Spec.GetConsumerAppName(), name),
				AppName:     prev.Spec.GetConsumerAppName(),
				ServiceName: name,
			})
		}
	}
	for _, next := range desired {
		if err := st.Add(next); err != nil {
			failures = append(failures, err)
			continue
		}
		n.emitter.Send(events.NewResourceChangedEvent(cache.Added, nil, next))
	}
	n.recordNacosConsumerEvents(old, current, eventType, name)
	return errors.Join(failures...)
}

// Both an empty service and a removed service have no desired instances.
func (n *NacosServiceEventSubscriber) syncRPCInstances(old, current *meshresource.NacosServiceResource, eventType cache.DeltaType) error {
	service := current
	if service == nil {
		service = old
	}
	st, err := n.storeRouter.ResourceKindRoute(meshresource.RPCInstanceKind)
	if err != nil {
		return err
	}
	desired := buildNacosRPCInstanceMap(current)
	// The informer has already persisted the raw service and may suppress
	// identical snapshots. Retry a failed projection here, not the raw write.
	attempt := 0
	return retry.OnError(retry.DefaultBackoff, func(error) bool { return true }, func() error {
		attempt++
		if attempt > 1 {
			raw, err := n.storeRouter.ResourceKindRoute(meshresource.NacosServiceKind)
			if err != nil {
				return err
			}
			obj, exists, err := raw.Get(service)
			if err != nil {
				return err
			}
			if exists != (current != nil) || (exists && !coremodel.Equal(obj.(coremodel.Resource).ResourceSpec(), current.Spec)) {
				// A newer snapshot superseded this event, including recreation.
				return nil
			}
		}
		resources, err := st.ListByIndexes([]index.IndexCondition{
			{IndexName: index.ByMeshIndex, Value: service.Mesh, Operator: index.Equals},
			{IndexName: index.ByRPCInstanceAppName, Value: service.Name, Operator: index.Equals},
		})
		if err != nil {
			return err
		}
		existing := make(map[string]*meshresource.RPCInstanceResource, len(resources))
		var failures []error
		for _, res := range resources {
			item, ok := res.(*meshresource.RPCInstanceResource)
			if !ok {
				return bizerror.NewAssertionError(meshresource.RPCInstanceKind, reflect.TypeOf(res).Name())
			}
			if item.Mesh != service.Mesh || item.Spec.AppName != service.Name {
				continue
			}
			key := item.ResourceKey()
			if desired[key] != nil {
				existing[key] = item
				continue
			}
			if err := st.Delete(item); err != nil {
				failures = append(failures, err)
				continue
			}
			n.emitter.Send(events.NewResourceChangedEvent(cache.Deleted, item, nil))
		}
		for key, item := range desired {
			if previous := existing[key]; previous != nil {
				if (eventType == cache.Sync || attempt > 1) && coremodel.Equal(previous.Spec, item.Spec) {
					if eventType == cache.Sync && attempt == 1 {
						n.emitter.Send(events.NewResourceChangedEvent(cache.Sync, previous, previous))
					}
					continue
				}
				if err := st.Update(item); err != nil {
					failures = append(failures, err)
					continue
				}
				n.emitter.Send(events.NewResourceChangedEvent(cache.Updated, previous, item))
			} else {
				if err := st.Add(item); err != nil {
					failures = append(failures, err)
					continue
				}
				n.emitter.Send(events.NewResourceChangedEvent(cache.Added, nil, item))
			}
		}
		if len(failures) > 0 {
			return errors.Join(failures...)
		}
		n.recordNacosInstanceEvents(old, current, eventType)
		return nil
	})
}

func (n *NacosServiceEventSubscriber) processDelete(serviceRes *meshresource.NacosServiceResource, eventType cache.DeltaType) error {
	if strings.HasPrefix(serviceRes.Name, "providers:") {
		logger.Infof("interface-level service ignored, service name: %s", serviceRes.Name)
		return nil
	}
	if strings.HasPrefix(serviceRes.Name, "consumers:") {
		return n.processConsumerMetadata(serviceRes, nil, eventType)
	}
	return n.syncRPCInstances(serviceRes, nil, eventType)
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
	if eventType != cache.Added && eventType != cache.Updated {
		return
	}

	oldConsumers := buildNacosConsumerMap(oldServiceRes)
	newConsumers := buildNacosConsumerMap(newServiceRes)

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
