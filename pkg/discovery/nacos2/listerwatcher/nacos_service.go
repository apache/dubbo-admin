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
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"dubbo.apache.org/dubbo-go/v3/common/constant"
	"github.com/duke-git/lancet/v2/slice"
	"github.com/go-co-op/gocron"
	nacosnamingclient "github.com/nacos-group/nacos-sdk-go/v2/clients/naming_client"
	nacosmodel "github.com/nacos-group/nacos-sdk-go/v2/model"
	nacosvo "github.com/nacos-group/nacos-sdk-go/v2/vo"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/tools/cache"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	discoverycfg "github.com/apache/dubbo-admin/pkg/config/discovery"
	"github.com/apache/dubbo-admin/pkg/core/logger"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
)

type NacosServiceListerWatcher struct {
	namingGroup         string
	cfg                 *discoverycfg.Config
	namingClient        nacosnamingclient.INamingClient
	watchingServices    map[string]*serviceSubscription
	failedDeletes       sync.Map // service name -> last stored resource
	failedNotifications sync.Map // service name -> replay of a committed deletion
	scheduler           *gocron.Scheduler
	resultChan          chan watch.Event
	done                chan struct{}
	stopOnce            sync.Once
}

type serviceSubscription struct {
	param    *nacosvo.SubscribeParam
	last     *meshresource.NacosServiceResource
	mu       sync.Mutex
	closed   bool
	lastPush time.Time
}

func NewNacosServiceListerWatcher(cfg *discoverycfg.Config, namingClient nacosnamingclient.INamingClient) *NacosServiceListerWatcher {
	group := constant.ServiceDiscoveryDefaultGroup
	if p := cfg.Properties.PlatformNacos; p != nil {
		group = p.Group
	} else {
		// The registry can contain multiple comma-separated endpoints.
		address, _, _ := strings.Cut(cfg.Address.Registry, "#")
		_, query, _ := strings.Cut(address, "?")
		q, _ := url.ParseQuery(query)
		group = cmp.Or(q.Get(constant.NacosGroupKey), q.Get(constant.GroupKey), q.Get(constant.RegistryGroupKey), group)
	}
	return &NacosServiceListerWatcher{
		namingGroup:      group,
		cfg:              cfg,
		namingClient:     namingClient,
		resultChan:       make(chan watch.Event),
		watchingServices: make(map[string]*serviceSubscription),
		scheduler:        gocron.NewScheduler(time.UTC),
		done:             make(chan struct{}),
	}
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
	// List replaces the entire store. An unreadable service is not a deletion.
	initial := make(map[string]*serviceSubscription, len(serviceNames))
	items := make([]*meshresource.NacosServiceResource, 0, len(serviceNames))
	for name := range serviceNames {
		resource, err := lw.getService(name)
		if err != nil {
			return nil, fmt.Errorf("get service %s: %w", name, err)
		}
		initial[name] = &serviceSubscription{last: resource}
		items = append(items, resource)
	}
	lw.watchingServices = initial
	return meshresource.NewNacosServiceResourceListWithItems(items...), nil
}

func (lw *NacosServiceListerWatcher) Watch(_ metav1.ListOptions) (watch.Interface, error) {
	_, err := lw.scheduler.Every(lw.cfg.Properties.ServiceWatchPeriod).Seconds().SingletonMode().Do(func() {
		startTime := time.Now()
		err := lw.fetchAndProcessService()
		if err != nil {
			logger.Errorf("fetch all service failed in nacos %s, cause: %v", lw.nacosAddress(), err)
			return
		}
		costs := time.Now().UnixMilli() - startTime.UnixMilli()
		logger.Debugf("finish fetching and processing all services in nacos %s, costs %dms", lw.nacosAddress(), costs)
	})
	if err != nil {
		return nil, bizerror.Wrap(err, bizerror.UnknownError,
			fmt.Sprintf("watch all services of nacos %s in a schedule occurs error", lw.mesh()))
	}
	lw.scheduler.StartAsync()
	return lw, nil
}

func (lw *NacosServiceListerWatcher) fetchAllServiceNames() (map[string]bool, error) {
	const pageSize = 100
	names := make(map[string]bool)
	var total int64
	for page := uint32(1); ; page++ {
		list, err := lw.namingClient.GetAllServicesInfo(nacosvo.GetAllServiceInfoParam{
			GroupName: lw.namingGroup, PageSize: pageSize, PageNo: page,
		})
		if err != nil {
			return nil, bizerror.Wrap(err, bizerror.NacosError, fmt.Sprintf("get Nacos service page %d in mesh %s", page, lw.mesh()))
		}
		if page == 1 {
			total = list.Count
		}
		if list.Count != total {
			return nil, fmt.Errorf("Nacos service count changed during scan")
		}
		for _, name := range list.Doms {
			if names[name] {
				return nil, fmt.Errorf("duplicate Nacos service %s during scan", name)
			}
			names[name] = true
		}
		if len(list.Doms) < pageSize || int64(len(names)) >= total {
			if int64(len(names)) != total {
				return nil, fmt.Errorf("incomplete Nacos service scan: got %d of %d", len(names), total)
			}
			return names, nil
		}
	}
}

func (lw *NacosServiceListerWatcher) fetchAndProcessService() error {
	started := time.Now()
	names, err := lw.fetchAllServiceNames()
	if err != nil {
		// An incomplete listing cannot confirm removals.
		return err
	}
	// Recover final notifications before unchanged services can fill the queue
	// again. A successful re-registration supersedes a pending deletion.
	lw.failedNotifications.Range(func(key, _ any) bool {
		name := key.(string)
		if !names[name] && lw.watchingServices[name] == nil {
			if replay, ok := lw.failedNotifications.LoadAndDelete(name); ok {
				replay.(func())()
			}
		}
		return true
	})
	// Reconcile failed deletions like a snapshot. Keep the old identity until
	// a fresh read or push succeeds, and never replace a newer subscription.
	lw.failedDeletes.Range(func(key, value any) bool {
		name := key.(string)
		lw.failedDeletes.Delete(name)
		sub := lw.watchingServices[name]
		if sub == nil {
			sub = &serviceSubscription{}
			lw.watchingServices[name] = sub
		}
		sub.mu.Lock()
		sub.last = cmp.Or(sub.last, value.(*meshresource.NacosServiceResource))
		sub.mu.Unlock()
		return true
	})
	var failures []error
	for name := range names {
		if err := lw.processNacosService(name, started); err != nil {
			failures = append(failures, err)
		}
	}
	for name, sub := range lw.watchingServices {
		if names[name] {
			continue
		}
		// Serialize the final deletion with already dispatched callbacks.
		sub.mu.Lock()
		if sub.lastPush.After(started) {
			sub.mu.Unlock()
			continue
		}
		sub.closed = true
		sub.mu.Unlock()
		if sub.param != nil {
			// Nacos identifies the listener by the address of the callback field.
			if err := lw.namingClient.Unsubscribe(sub.param); err != nil {
				failures = append(failures, fmt.Errorf("unsubscribe %s: %w", name, err))
			}
		}
		if sub.last != nil {
			lw.send(watch.Deleted, sub.last)
		}
		delete(lw.watchingServices, name)
	}
	return errors.Join(failures...)
}

func (lw *NacosServiceListerWatcher) processNacosService(name string, started time.Time) error {
	sub := lw.watchingServices[name]
	if sub == nil || sub.param == nil {
		if err := lw.subscribeService(name); err != nil {
			return err
		}
		sub = lw.watchingServices[name]
	}
	// Subscribe does not guarantee an initial callback. Read the SDK snapshot
	// outside the lock, then prefer any newer push received during this poll.
	resource, err := lw.getService(name)
	sub.mu.Lock()
	defer sub.mu.Unlock()
	if sub.lastPush.After(started) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("get service %s: %w", name, err)
	}
	sub.last = resource
	lw.send(watch.Modified, resource)
	return nil
}

func (lw *NacosServiceListerWatcher) subscribeService(serviceName string) error {
	sub := &serviceSubscription{}
	if previous := lw.watchingServices[serviceName]; previous != nil {
		sub.last = previous.last
	}
	sub.param = &nacosvo.SubscribeParam{
		GroupName: lw.namingGroup, ServiceName: serviceName,
		SubscribeCallback: func(instances []nacosmodel.Instance, err error) {
			sub.mu.Lock()
			defer sub.mu.Unlock()
			if sub.closed {
				return
			}
			if err != nil {
				logger.Errorf("subscribe service %s failed in mesh %s: %v", serviceName, lw.mesh(), err)
				return
			}
			sub.lastPush = time.Now()
			resource := lw.toNacosServiceResource(serviceName, instances)
			sub.last = resource
			lw.send(watch.Modified, resource)
		},
	}
	if err := lw.namingClient.Subscribe(sub.param); err != nil {
		// The SDK may have registered the callback before the request failed.
		sub.mu.Lock()
		sub.closed = true
		// The callback may already have emitted a resource. Retain its
		// identity for removal or a fresh subscription on the next poll.
		if sub.last != nil {
			lw.watchingServices[serviceName] = &serviceSubscription{last: sub.last}
		}
		sub.mu.Unlock()
		return fmt.Errorf("subscribe %s: %w", serviceName, errors.Join(err, lw.namingClient.Unsubscribe(sub.param)))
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
		}
	})
	resource.Spec = &meshproto.NacosService{
		ServiceKey: serviceName,
		Instances:  nacosInstances,
	}
	return resource
}

func (lw *NacosServiceListerWatcher) RetryNotification(res coremodel.Resource, replay func()) {
	lw.failedNotifications.Store(res.ResourceMeta().Name, replay)
}

func (lw *NacosServiceListerWatcher) ForgetNotification(res coremodel.Resource) {
	lw.failedNotifications.Delete(res.ResourceMeta().Name)
}

func (lw *NacosServiceListerWatcher) RetryDelete(res coremodel.Resource) {
	lw.failedDeletes.Store(res.ResourceMeta().Name, res)
}

func (lw *NacosServiceListerWatcher) SkipUnchanged(delta cache.DeltaType) bool {
	return delta == cache.Updated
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
