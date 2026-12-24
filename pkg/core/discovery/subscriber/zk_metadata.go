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
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strconv"
	"strings"

	"k8s.io/client-go/tools/cache"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	"github.com/apache/dubbo-admin/pkg/common/constants"
	"github.com/apache/dubbo-admin/pkg/core/events"
	"github.com/apache/dubbo-admin/pkg/core/logger"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store"
)

type ZKMetadataEventSubscriber struct {
	CollectAvailability bool
	emitter             events.Emitter
	storeRouter         store.Router
}

func NewZKMetadataEventSubscriber(eventEmitter events.Emitter, storeRouter store.Router) *ZKMetadataEventSubscriber {
	return &ZKMetadataEventSubscriber{
		emitter:     eventEmitter,
		storeRouter: storeRouter,
	}
}

func (z *ZKMetadataEventSubscriber) ResourceKind() coremodel.ResourceKind {
	return meshresource.ZKMetadataKind
}

func (z *ZKMetadataEventSubscriber) Name() string {
	return "Discovery-" + z.ResourceKind().ToString()
}

func (z *ZKMetadataEventSubscriber) AsyncEnabled() bool {
	return true
}

func (z *ZKMetadataEventSubscriber) ProcessEvent(event events.Event) error {
	newObj, ok := event.NewObj().(*meshresource.ZKMetadataResource)
	if !ok && event.NewObj() != nil {
		return bizerror.NewAssertionError(reflect.TypeOf(newObj), event.NewObj())
	}
	oldObj, ok := event.OldObj().(*meshresource.ZKMetadataResource)
	if !ok && event.OldObj() != nil {
		return bizerror.NewAssertionError(reflect.TypeOf(oldObj), event.OldObj())
	}
	var processErr error
	switch event.Type() {
	case cache.Added, cache.Updated, cache.Replaced, cache.Sync:
		if newObj == nil || newObj.Spec == nil {
			errStr := "process zk metadata upsert event, but new obj is nil, skipped processing"
			logger.Errorf(errStr)
			return bizerror.New(bizerror.EventError, errStr)
		}
		processErr = z.processUpsert(newObj, oldObj)
	case cache.Deleted:
		if oldObj == nil {
			errStr := "process zk metadata delete event, but old obj is nil, skipped processing"
			logger.Errorf(errStr)
			return bizerror.New(bizerror.EventError, errStr)
		}
		processErr = z.processDelete(oldObj)
	}
	if processErr != nil {
		logger.Errorf("process zk metadata event failed, cause: %s, event: %s", processErr.Error(), event.String())
		return processErr
	}
	logger.Infof("process zk metadata event successfully, event: %s", event.String())
	return nil
}

func (z *ZKMetadataEventSubscriber) processUpsert(metadataRes, previous *meshresource.ZKMetadataResource) error {
	paths := strings.Split(metadataRes.Spec.NodePath, constants.PathSeparator)
	if len(paths) == 5 && paths[1] == "dubbo" && paths[3] == "providers" {
		if !z.CollectAvailability {
			return nil
		}
		resource := zkInterfaceRegistration(metadataRes.Mesh, metadataRes.Spec.NodePath)
		if resource == nil {
			return fmt.Errorf("invalid zk provider registration %q", metadataRes.Spec.NodePath)
		}
		return z.upsertApplicationMetadata(resource)
	}
	if len(paths) < 2 {
		return bizerror.New(bizerror.ZKError, fmt.Sprintf("invalid zk metadata node path: %s", metadataRes.Spec.NodePath))
	}
	// Dubbo reports metadata as JSON objects. Intermediate znodes may have
	// empty data or a plain host address, even at the depth of an app revision.
	if !hasMetadataObject(metadataRes.Spec.NodeData) {
		if previous != nil && previous.Spec != nil && hasMetadataObject(previous.Spec.NodeData) {
			// An empty Java node still exists. Only deletion permits Go fallback.
			if app, revision, ok := ZKApplicationMetadataPath(paths); ok && len(paths) == 5 {
				return z.deleteMetadata(meshresource.NewRPCInstanceMetadataResourceWithAttributes(app+"@"+revision, metadataRes.Mesh))
			}
			return z.processDelete(previous)
		}
		return nil
	}
	switch serviceMetadataSide(paths) {
	case constants.ProviderSide:
		return z.upsertProviderDefinition(metadataRes, previous)
	case constants.ConsumerSide:
		return processMetadataUpsert[*meshresource.ServiceConsumerMetadataResource](
			meshresource.ToServiceConsumerMetadataByRawData(metadataRes.Mesh, metadataRes.Spec.NodeData), z.storeRouter, z.emitter)
	}
	if !z.CollectAvailability {
		return nil
	}
	if app, revision, ok := ZKApplicationMetadataPath(paths); ok {
		return z.reconcileRevision(metadataRes.Mesh, app, revision, len(paths) == 4, metadataRes.Spec.NodeData)
	}
	logger.Warnf("unknown metadata, node path: %s, node data: %s", metadataRes.Spec.NodePath, metadataRes.Spec.NodeData)
	return nil
}

// Interface metadata ends with <side>/<application>, with up to two
// optional version and group segments before <side>.
func serviceMetadataSide(parts []string) string {
	if len(parts) < 6 || len(parts) > 8 || parts[0] != "" || parts[1] != "dubbo" ||
		parts[2] != "metadata" || parts[3] == "" || parts[len(parts)-1] == "" {
		return ""
	}
	return parts[len(parts)-2]
}

func hasMetadataObject(data string) bool {
	return strings.HasPrefix(strings.TrimSpace(data), "{")
}

func providerDefinition(resource *meshresource.ZKMetadataResource) *meshresource.ServiceProviderMetadataResource {
	if resource == nil || resource.Spec == nil || !hasMetadataObject(resource.Spec.NodeData) {
		return nil
	}
	definition, _ := meshresource.ToServiceProviderMetadataRes(resource.Mesh, resource.Spec.NodeData).(*meshresource.ServiceProviderMetadataResource)
	if definition == nil || strings.TrimSpace(definition.Spec.ServiceName) == "" {
		return nil
	}
	return definition
}

func (z *ZKMetadataEventSubscriber) upsertProviderDefinition(resource, previous *meshresource.ZKMetadataResource) error {
	definition := providerDefinition(resource)
	if definition == nil {
		// The raw store already holds the new bytes, so a later delete may
		// have only the malformed payload. Retire the previous contract now.
		return errors.Join(bizerror.New(bizerror.ZKError, "cannot decode provider metadata"), z.processDelete(previous))
	}
	if err := processMetadataUpsert[*meshresource.ServiceProviderMetadataResource](definition, z.storeRouter, z.emitter); err != nil {
		return err
	}
	if old := providerDefinition(previous); old != nil && old.ResourceKey() != definition.ResourceKey() {
		return z.deleteMetadata(old)
	}
	return nil
}

// ZKApplicationMetadataPath recognizes Java and Go revision nodes while
// excluding the other subtrees watched under /dubbo.
func ZKApplicationMetadataPath(parts []string) (string, string, bool) {
	if len(parts) < 4 || parts[0] != "" || parts[1] != "dubbo" {
		return "", "", false
	}
	if len(parts) == 5 && parts[2] == "metadata" {
		if parts[3] != "" && parts[4] != "" && parts[4] != constants.ProviderSide && parts[4] != constants.ConsumerSide {
			return parts[3], parts[4], true
		}
	}
	if len(parts) != 4 || parts[2] == "" || parts[2] == "mapping" || parts[2] == "config" || parts[2] == "metadata" {
		return "", "", false
	}
	switch parts[3] {
	case "", "providers", "consumers", "routers", "configurators":
		return "", "", false
	}
	return parts[2], parts[3], true
}

// Match invocation's Java-first lookup. Only Go events and Java removals
// need to consult the other node. Both layouts share one derived record.
func (z *ZKMetadataEventSubscriber) reconcileRevision(mesh, app, revision string, goNode bool, data string) error {
	if z.CollectAvailability && (goNode || data == "") {
		raw, err := z.storeRouter.ResourceKindRoute(meshresource.ZKMetadataKind)
		if err != nil {
			return err
		}
		path := "/dubbo/" + app + "/" + revision
		if goNode {
			path = "/dubbo/metadata/" + app + "/" + revision
		}
		key := meshresource.RegistryResourceKey(mesh, path)
		item, exists, err := raw.GetByKey(key)
		if err != nil {
			return err
		}
		if other, ok := item.(*meshresource.ZKMetadataResource); exists && ok && other.ResourceKey() == key && other.Spec != nil {
			if goNode {
				return nil
			}
			data = other.Spec.NodeData
		}
	}
	if data == "" {
		return z.deleteMetadata(meshresource.NewRPCInstanceMetadataResourceWithAttributes(app+"@"+revision, mesh))
	}
	resource, err := meshresource.ParseRPCInstanceMetadata(mesh, app, revision, data)
	if err != nil {
		return err
	}
	return z.upsertApplicationMetadata(resource)
}

func (z *ZKMetadataEventSubscriber) upsertApplicationMetadata(resource *meshresource.RPCInstanceMetadataResource) error {
	st, err := z.storeRouter.ResourceKindRoute(meshresource.RPCInstanceMetadataKind)
	if err != nil {
		return err
	}
	old, exists, err := st.GetByKey(resource.ResourceKey())
	if err != nil {
		return err
	}
	if !exists {
		if err := st.Add(resource); err != nil {
			return err
		}
		z.emitter.Send(events.NewResourceChangedEvent(cache.Added, nil, resource))
		return nil
	}
	if err := st.Update(resource); err != nil {
		return err
	}
	z.emitter.Send(events.NewResourceChangedEvent(cache.Updated, old.(coremodel.Resource), resource))
	return nil
}

func (z *ZKMetadataEventSubscriber) processDelete(resource *meshresource.ZKMetadataResource) error {
	if resource == nil || resource.Spec == nil {
		return nil
	}
	path := resource.Spec.NodePath
	parts := strings.Split(path, constants.PathSeparator)
	if serviceMetadataSide(parts) == constants.ProviderSide {
		// The relist tombstone contains the previous definition. It supplies both
		// version and group even when the znode path omits one of them.
		if definition := providerDefinition(resource); definition != nil {
			return z.deleteMetadata(definition)
		}
		return nil
	}
	// Retire persisted registrations even if MCP was disabled after they were added.
	if registration := zkInterfaceRegistration(resource.Mesh, path); registration != nil {
		return z.deleteMetadata(registration)
	}
	if app, revision, ok := ZKApplicationMetadataPath(parts); ok {
		return z.reconcileRevision(resource.Mesh, app, revision, len(parts) == 4, "")
	}
	return nil
}

func (z *ZKMetadataEventSubscriber) deleteMetadata(resource coremodel.Resource) error {
	st, err := z.storeRouter.ResourceKindRoute(resource.ResourceKind())
	if err != nil {
		return err
	}
	old, exists, err := st.GetByKey(resource.ResourceKey())
	if err != nil || !exists {
		return err
	}
	previous, ok := old.(coremodel.Resource)
	if !ok {
		return bizerror.NewAssertionError(reflect.TypeOf(previous), old)
	}
	if previous.ResourceKey() != resource.ResourceKey() {
		return nil
	}
	if err := st.Delete(previous); err != nil {
		return err
	}
	recordMetadataPlatformEvent(z.storeRouter, previous, "deleted")
	z.emitter.Send(events.NewResourceChangedEvent(cache.Deleted, previous, nil))
	return nil
}

// processMetadataUpsert handle service provider/consumer metadata upsert
func processMetadataUpsert[T coremodel.Resource](
	newMetadataRes coremodel.Resource,
	router store.Router,
	emitter events.Emitter) error {
	if newMetadataRes == nil {
		return bizerror.New(bizerror.ZKError, "cannot unmarshal metadata")
	}
	st, err := router.ResourceKindRoute(newMetadataRes.ResourceKind())
	if err != nil {
		logger.Errorf("get %s store failed, cause: %s", newMetadataRes.ResourceKind(), err.Error())
		return err
	}
	oldRes, exists, err := st.GetByKey(newMetadataRes.ResourceKey())
	if err != nil {
		logger.Errorf("get metadata %s from store failed, cause: %s", newMetadataRes.ResourceKey(), err.Error())
		return err
	}
	if !exists {
		err := st.Add(newMetadataRes)
		if err != nil {
			logger.Errorf("add metadata %s to store failed, cause: %s", newMetadataRes.ResourceKey(), err.Error())
			return err
		}
		recordMetadataPlatformEvent(router, newMetadataRes, "added")
		emitter.Send(events.NewResourceChangedEvent(cache.Added, nil, newMetadataRes))
		return nil
	}

	err = st.Update(newMetadataRes)
	if err != nil {
		logger.Errorf("update metadata %s to store failed, cause: %s", newMetadataRes.ResourceKey(), err.Error())
		return err
	}

	var oldMetadataRes T
	oldMetadataRes, ok := oldRes.(T)
	if !ok {
		logger.Errorf("cannot convert old metadata %s to %T", newMetadataRes.ResourceKey(), oldMetadataRes)
		return bizerror.NewAssertionError(reflect.TypeOf(oldMetadataRes), oldRes)
	}

	recordMetadataPlatformEvent(router, newMetadataRes, "updated")
	emitter.Send(events.NewResourceChangedEvent(cache.Updated, oldMetadataRes, newMetadataRes))
	return nil
}

func recordMetadataPlatformEvent(router store.Router, res coremodel.Resource, action string) {
	switch item := res.(type) {
	case *meshresource.ServiceProviderMetadataResource:
		if item.Spec == nil {
			return
		}
		RecordRegistryEvent(router, RegistryEventInput{
			Mesh:        item.Mesh,
			Source:      "Zookeeper",
			SourceType:  "zookeeper",
			Category:    "metadata",
			Action:      action,
			Message:     fmt.Sprintf("Zookeeper provider metadata %s: %s -> %s", action, item.Spec.ProviderAppName, item.Spec.ServiceName),
			AppName:     item.Spec.ProviderAppName,
			ServiceName: item.Spec.ServiceName,
		})
	case *meshresource.ServiceConsumerMetadataResource:
		if item.Spec == nil {
			return
		}
		RecordRegistryEvent(router, RegistryEventInput{
			Mesh:        item.Mesh,
			Source:      "Zookeeper",
			SourceType:  "zookeeper",
			Category:    "metadata",
			Action:      action,
			Message:     fmt.Sprintf("Zookeeper consumer metadata %s: %s -> %s", action, item.Spec.ConsumerAppName, item.Spec.ServiceName),
			AppName:     item.Spec.ConsumerAppName,
			ServiceName: item.Spec.ServiceName,
		})
	}
}

func zkInterfaceRegistration(mesh, path string) *meshresource.RPCInstanceMetadataResource {
	parts := strings.Split(path, constants.PathSeparator)
	if len(parts) != 5 || parts[1] != "dubbo" || parts[3] != "providers" {
		return nil
	}
	decoded, err := url.PathUnescape(parts[4])
	if err != nil {
		return nil
	}
	endpoint, err := url.Parse(decoded)
	if err != nil || endpoint.Hostname() == "" || endpoint.Scheme == "" {
		return nil
	}
	port, err := strconv.ParseInt(endpoint.Port(), 10, 64)
	if err != nil || port <= 0 {
		return nil
	}
	params := endpoint.Query()
	app := params.Get(constants.Application)
	service := parts[2]
	if service == "" {
		return nil
	}
	group, version := params.Get(constants.GroupKey), params.Get(constants.VersionKey)
	available := meshresource.ProviderEnabled(params.Get("enabled"), params.Get("disabled"), params.Get("weight"))
	// A provider can create its replacement znode before deleting the old one.
	// Keep one record per path so a late delete only removes that registration.
	name := fmt.Sprintf("interface:%x", sha256.Sum256([]byte(path)))
	res := meshresource.NewRPCInstanceMetadataResourceWithAttributes(name, mesh)
	res.Spec = &meshproto.RPCInstanceMetadata{
		App:          app,
		InstanceName: meshresource.BuildInstanceResName(app, endpoint.Hostname(), port),
		Available:    &available,
		Services: map[string]*meshproto.ServiceInfo{
			meshresource.BuildServiceIdentityKey(service, version, group): {
				Name: service, Group: group, Version: version, Protocol: endpoint.Scheme, Port: port,
			},
		},
	}
	return res
}
