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

package listerwatcher

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"dubbo.apache.org/dubbo-go/v3/common/constant"
	"github.com/duke-git/lancet/v2/slice"
	"github.com/go-co-op/gocron"
	nacosconfigclient "github.com/nacos-group/nacos-sdk-go/v2/clients/config_client"
	nacosnamingclient "github.com/nacos-group/nacos-sdk-go/v2/clients/naming_client"
	nacosmodel "github.com/nacos-group/nacos-sdk-go/v2/model"
	nacosvo "github.com/nacos-group/nacos-sdk-go/v2/vo"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/tools/cache"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	"github.com/apache/dubbo-admin/pkg/common/constants"
	discoverycfg "github.com/apache/dubbo-admin/pkg/config/discovery"
	"github.com/apache/dubbo-admin/pkg/core/clients"
	"github.com/apache/dubbo-admin/pkg/core/logger"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
)

type NacosServiceListerWatcher struct {
	namingGroup     string
	cfg             *discoverycfg.Config
	namingClient    nacosnamingclient.INamingClient
	configClient    nacosconfigclient.IConfigClient
	resolveMetadata bool
	// A nil subscription is a service seen by List before Watch starts.
	watchingServices   map[string]*serviceSubscription
	scheduler          *gocron.Scheduler
	resultChan         chan watch.Event
	done               chan struct{}
	stopOnce           sync.Once
	watchHealth        func(error)
	healthMu           sync.Mutex
	pollError          error
	subscriptionErrors map[string]error
}

type serviceSubscription struct {
	param    nacosvo.SubscribeParam
	mu       sync.Mutex
	closed   bool
	lastPush time.Time
}

func NewNacosServiceListerWatcher(cfg *discoverycfg.Config, namingClient nacosnamingclient.INamingClient, configClient nacosconfigclient.IConfigClient) *NacosServiceListerWatcher {
	group := constant.ServiceDiscoveryDefaultGroup
	if p := cfg.Properties.PlatformNacos; p != nil {
		group = p.Group
	} else if u, err := clients.NacosURL(cfg.Address.Registry); err == nil {
		group = u.GetParam(constant.NacosGroupKey, group)
	}
	return &NacosServiceListerWatcher{
		namingGroup:      group,
		cfg:              cfg,
		namingClient:     namingClient,
		configClient:     configClient,
		resultChan:       make(chan watch.Event),
		watchingServices: make(map[string]*serviceSubscription),
		scheduler:        gocron.NewScheduler(time.UTC),
		done:             make(chan struct{}),
	}
}

// SetAvailabilityMetadataEnabled is called before discovery starts.
func (lw *NacosServiceListerWatcher) SetAvailabilityMetadataEnabled(enabled bool) {
	lw.resolveMetadata = enabled && lw.configClient != nil
}

func (lw *NacosServiceListerWatcher) getService(name string) (*meshresource.NacosServiceResource, error) {
	service, err := lw.namingClient.GetService(nacosvo.GetServiceParam{
		GroupName: lw.namingGroup, ServiceName: name,
	})
	if err != nil {
		return nil, err
	}
	return lw.toNacosServiceResource(name, service.Hosts), nil
}

func (lw *NacosServiceListerWatcher) List(_ metav1.ListOptions) (k8sruntime.Object, error) {
	serviceNames, err := lw.fetchAllServiceNames()
	if err != nil {
		return nil, err
	}
	nacosServiceList := meshresource.NewNacosServiceResourceListWithItems()
	resList := make([]*meshresource.NacosServiceResource, 0)
	for _, serviceName := range serviceNames {
		if _, exists := lw.watchingServices[serviceName]; !exists {
			lw.watchingServices[serviceName] = nil
		}
		resource, err := lw.getService(serviceName)
		lw.reportServiceHealth(serviceName, err)
		if err != nil {
			logger.Errorf("get instances of service %s failed in nacos %s, cause: %v", serviceName, lw.nacosAddress(), err)
			continue
		}
		resList = append(resList, resource)
	}
	nacosServiceList.Items = resList
	return nacosServiceList, nil
}

func (lw *NacosServiceListerWatcher) Watch(_ metav1.ListOptions) (watch.Interface, error) {
	_, err := lw.scheduler.Every(lw.cfg.Properties.ServiceWatchPeriod).Seconds().SingletonMode().Do(func() {
		startTime := time.Now()
		err := lw.fetchAndProcessService()
		if err != nil {
			logger.Errorf("fetch all service failed in nacos %s, cause: %v", lw.nacosAddress(), err)
			lw.reportHealth(err)
			return
		}
		lw.reportHealth(nil)
		costs := time.Now().UnixMilli() - startTime.UnixMilli()
		logger.Debugf("finish fetching and processing all services in nacos %s, costs %dms", lw.nacosAddress(), costs)
	})
	if err != nil {
		return nil, bizerror.Wrap(err, bizerror.UnknownError,
			fmt.Sprintf("watch all services of nacos %s in a schedule occurs error", lw.mesh()))
	}
	// Preserve partial List failures until the affected service recovers.
	lw.reportHealth(nil)
	lw.scheduler.StartAsync()
	return lw, nil
}

func (lw *NacosServiceListerWatcher) fetchAllServiceNames() ([]string, error) {
	serviceNameList := make([]string, 0)
	var pageNum uint32 = 1
	var pageSize uint32 = 100
	// If the number of serviceInfos is less than the page size, it means that the last page has been reached
	for {
		serviceNames, err := lw.listPage(pageNum, pageSize)
		if err != nil {
			return nil, err
		}
		serviceNameList = append(serviceNameList, serviceNames...)
		if len(serviceNames) < int(pageSize) {
			break
		}
		pageNum++
	}
	return serviceNameList, nil
}

func (lw *NacosServiceListerWatcher) fetchAndProcessService() error {
	started := time.Now()
	names, err := lw.fetchAllServiceNames()
	if err != nil {
		// An incomplete listing cannot confirm removals.
		return err
	}
	seen := make(map[string]bool, len(names))
	var failures []error
	for _, name := range names {
		seen[name] = true
		if err := lw.processNacosService(name); err != nil {
			failures = append(failures, err)
		}
	}
	for name, sub := range lw.watchingServices {
		if seen[name] {
			continue
		}
		if sub != nil {
			// Serialize the final deletion with already dispatched callbacks.
			sub.mu.Lock()
			if sub.lastPush.After(started) {
				sub.mu.Unlock()
				continue
			}
			sub.closed = true
			sub.mu.Unlock()
			// The SDK identifies the callback by the address of the param field.
			if err := lw.namingClient.Unsubscribe(&sub.param); err != nil {
				failures = append(failures, fmt.Errorf("unsubscribe %s: %w", name, err))
			}
		}
		lw.send(watch.Deleted, lw.toNacosServiceResource(name, nil))
		delete(lw.watchingServices, name)
		lw.reportServiceHealth(name, nil)
	}
	return errors.Join(failures...)
}

func (lw *NacosServiceListerWatcher) processNacosService(serviceName string) error {
	sub := lw.watchingServices[serviceName]
	if sub == nil {
		return lw.subscribeService(serviceName)
	}
	// Keep the network read outside the lock. A callback may have
	// delivered fresher instances while Naming or Config was responding.
	started := time.Now()
	resource, err := lw.getService(serviceName)
	sub.mu.Lock()
	defer sub.mu.Unlock()
	if sub.closed || sub.lastPush.After(started) {
		return nil
	}
	if err != nil {
		return err
	}
	lw.send(watch.Modified, resource)
	lw.reportServiceHealth(serviceName, nil)
	return nil
}

func (lw *NacosServiceListerWatcher) listPage(pageNo, pageSize uint32) ([]string, error) {
	serviceNames := make([]string, 0, pageSize)
	serviceInfos, err := lw.namingClient.GetAllServicesInfo(nacosvo.GetAllServiceInfoParam{GroupName: lw.namingGroup,
		PageSize: pageSize,
		PageNo:   pageNo,
	})

	if err != nil {
		return nil, bizerror.Wrap(err, bizerror.NacosError,
			fmt.Sprintf("get service names failed in nacos %s failed, page size: %d, page num: %d", lw.nacosAddress(), pageSize, pageNo))
	}
	serviceNames = append(serviceNames, serviceInfos.Doms...)

	return serviceNames, nil
}

func (lw *NacosServiceListerWatcher) subscribeService(serviceName string) error {
	sub := &serviceSubscription{}
	sub.param = nacosvo.SubscribeParam{
		GroupName: lw.namingGroup, ServiceName: serviceName,
		SubscribeCallback: func(instances []nacosmodel.Instance, err error) {
			sub.mu.Lock()
			defer sub.mu.Unlock()
			if sub.closed {
				return
			}
			sub.lastPush = time.Now()
			if err == nil {
				lw.send(watch.Modified, lw.toNacosServiceResource(serviceName, instances))
			}
			lw.reportServiceHealth(serviceName, err)
		},
	}
	if err := lw.namingClient.Subscribe(&sub.param); err != nil {
		// The SDK may have registered the callback before the request failed.
		sub.mu.Lock()
		sub.closed = true
		sub.mu.Unlock()
		return fmt.Errorf("subscribe %s: %w", serviceName, errors.Join(err, lw.namingClient.Unsubscribe(&sub.param)))
	}
	lw.watchingServices[serviceName] = sub
	return nil
}

func (lw *NacosServiceListerWatcher) toNacosServiceResource(serviceName string, instances []nacosmodel.Instance) *meshresource.NacosServiceResource {
	resource := meshresource.NewNacosServiceResourceWithAttributes(serviceName, lw.mesh())
	if lw.cfg.Properties.PlatformNacos != nil {
		instances = slice.Filter(instances, func(_ int, item nacosmodel.Instance) bool { return item.Metadata["dubbo.apache.org/pod-uid"] == "" })
	}
	nacosInstances := slice.Map(instances, func(index int, item nacosmodel.Instance) *meshproto.NacosInstance {
		return &meshproto.NacosInstance{
			Ip:       item.Ip,
			Port:     int64(item.Port),
			Metadata: item.Metadata,
			Healthy:  item.Healthy,
			Enabled:  item.Enable,
			Weight:   item.Weight,
		}
	})
	resource.Spec = &meshproto.NacosService{
		ServiceKey: serviceName,
		Instances:  nacosInstances,
	}
	// Naming remains authoritative for instances. A missing revision makes
	// protocol evidence incomplete and is retried on the next poll.
	if lw.resolveMetadata {
		if err := lw.resolveRevisions(resource); err != nil {
			logger.Warnf("incomplete Nacos metadata for %s in mesh %s: %v", serviceName, lw.mesh(), err)
		}
	}
	return resource
}

func (lw *NacosServiceListerWatcher) resolveRevisions(resource *meshresource.NacosServiceResource) error {
	if strings.HasPrefix(resource.Name, "providers:") || strings.HasPrefix(resource.Name, "consumers:") {
		return nil
	}
	applications := make(map[string]map[string]struct{})
	for _, instance := range resource.Spec.Instances {
		if instance == nil {
			continue
		}
		app := instance.Metadata[constants.Application]
		if app == "" {
			var params map[string]string
			if err := json.Unmarshal([]byte(instance.Metadata[constants.URLParamsKey]), &params); err == nil {
				app = params[constants.Application]
			}
		}
		if app == "" {
			app = resource.Name
		}
		revision := instance.Metadata[constants.MetadataRevisionKey]
		if app != "" && revision != "" {
			if applications[app] == nil {
				applications[app] = make(map[string]struct{})
			}
			applications[app][revision] = struct{}{}
		}
	}
	var failures []error
	for app, appRevisions := range applications {
		for revision := range appRevisions {
			content, err := lw.configClient.GetConfig(nacosvo.ConfigParam{DataId: app, Group: revision})
			if err != nil {
				failures = append(failures, fmt.Errorf("fetch metadata for %s revision %s: %w", app, revision, err))
				continue
			}
			if content == "" {
				continue
			}
			metadata, err := meshresource.ParseRPCInstanceMetadata(resource.Mesh, app, revision, content)
			if err != nil {
				failures = append(failures, fmt.Errorf("parse metadata for %s revision %s: %w", app, revision, err))
				continue
			}
			resource.Spec.Revisions = append(resource.Spec.Revisions, metadata.Spec)
		}
	}
	// Stable ordering avoids spurious updates from map iteration.
	slices.SortFunc(resource.Spec.Revisions, func(a, b *meshproto.RPCInstanceMetadata) int {
		if a.App != b.App {
			return strings.Compare(a.App, b.App)
		}
		return strings.Compare(a.Revision, b.Revision)
	})
	return errors.Join(failures...)
}

func (lw *NacosServiceListerWatcher) ResourceKind() coremodel.ResourceKind {
	return meshresource.NacosServiceKind
}

func (lw *NacosServiceListerWatcher) TransformFunc() cache.TransformFunc {
	return nil
}

func (lw *NacosServiceListerWatcher) send(kind watch.EventType, resource *meshresource.NacosServiceResource) {
	select {
	case lw.resultChan <- watch.Event{Type: kind, Object: resource}:
	case <-lw.done:
	}
}

func (lw *NacosServiceListerWatcher) Stop() {
	lw.stopOnce.Do(func() {
		close(lw.done)
		lw.scheduler.Stop()
		lw.namingClient.CloseClient()
	})
}

func (lw *NacosServiceListerWatcher) ResultChan() <-chan watch.Event {
	return lw.resultChan
}

func (lw *NacosServiceListerWatcher) nacosAddress() string {
	return lw.cfg.Address.Registry
}

func (lw *NacosServiceListerWatcher) mesh() string {
	return lw.cfg.ID
}

func (lw *NacosServiceListerWatcher) SetWatchHealthHandler(handler func(error)) {
	lw.watchHealth = handler
}

func (lw *NacosServiceListerWatcher) reportHealth(err error) {
	lw.healthMu.Lock()
	defer lw.healthMu.Unlock()
	lw.pollError = err
	lw.emitHealth()
}

func (lw *NacosServiceListerWatcher) reportServiceHealth(service string, err error) {
	lw.healthMu.Lock()
	defer lw.healthMu.Unlock()
	if lw.subscriptionErrors == nil {
		lw.subscriptionErrors = make(map[string]error)
	}
	if err == nil {
		delete(lw.subscriptionErrors, service)
	} else {
		lw.subscriptionErrors[service] = err
	}
	lw.emitHealth()
}

func (lw *NacosServiceListerWatcher) emitHealth() {
	err := lw.pollError
	if err == nil {
		for _, subscriptionError := range lw.subscriptionErrors {
			err = subscriptionError
			break
		}
	}
	if lw.watchHealth != nil {
		lw.watchHealth(err)
	}
}
