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

package invocation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dubbo.apache.org/dubbo-go/v3/common"
	"dubbo.apache.org/dubbo-go/v3/common/constant"
	"dubbo.apache.org/dubbo-go/v3/common/extension"
	"dubbo.apache.org/dubbo-go/v3/metadata"
	"dubbo.apache.org/dubbo-go/v3/metadata/info"
	"dubbo.apache.org/dubbo-go/v3/metadata/report"
	"dubbo.apache.org/dubbo-go/v3/registry"
	"dubbo.apache.org/dubbo-go/v3/remoting"
	"github.com/dubbogo/go-zookeeper/zk"
	gxset "github.com/dubbogo/gost/container/set"
	gxzk "github.com/dubbogo/gost/database/kv/zk"
	"github.com/dubbogo/gost/gof/observer"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/core/logger"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
)

const (
	applicationRegistryProtocol = "dubbo-admin-mcp-application"
	applicationNativeProtocol   = "mcp.registry.protocol"
	nativeRegistryNamespace     = "mcp.registry.namespace"
	mappingGroup                = "mapping"
)

func init() {
	extension.SetRegistry(applicationRegistryProtocol, newApplicationRegistry)
}

// The SDK reads its listener map without locking. Bind each application
// directly to the native watch and reuse SDK discovery for snapshots.
type instanceWatch func(app string, refresh func()) (stop func(), err error)

// applicationRegistry adapts the pinned SDK's application discovery and metadata
// readers to the standard SDK directory. The stock application registry reads
// mappings and remote revisions through a process-wide default metadata report.
// Both reads here use the registry configured for this reference.
type applicationRegistry struct {
	url            *common.URL
	discovery      registry.ServiceDiscovery
	watchInstances instanceWatch
	report         report.MetadataReport
	zk             *gxzk.ZookeeperClient
	zkRoot         string
	destroyed      atomic.Bool
	mu             sync.Mutex
	subs           map[registry.NotifyListener]*applicationSubscription
}

func newApplicationRegistry(url *common.URL) (registry.Registry, error) {
	native := url.Clone()
	native.Protocol = url.GetParam(applicationNativeProtocol, "")
	native.SetParam(constant.RegistryKey, native.Protocol)
	native.SetParam(constant.RegistryNamespaceKey, url.GetParam(nativeRegistryNamespace, ""))
	native.SetParam(constant.MetadataReportNamespaceKey, native.GetParam(constant.RegistryNamespaceKey, ""))
	if group := native.GetParam(constant.RegistryGroupKey, ""); group != "" {
		if native.GetParam(constant.MetadataReportGroupKey, "") == "" {
			native.SetParam(constant.MetadataReportGroupKey, group)
		}
	}
	native.SetParam(constant.TimeoutKey, native.GetParam(constant.RegistryTimeoutKey, constant.DefaultRegTimeout))
	result := &applicationRegistry{url: url, subs: make(map[registry.NotifyListener]*applicationSubscription)}
	if native.Protocol == constant.NacosKey {
		native.SetParam(constant.ClientNameKey, nacosClientName(url.GetParam(constant.RegistryNamespaceKey, "")))
		naming, err := prepareProviderNaming(native, nil)
		if err != nil {
			return nil, err
		}
		defer naming.Close()
		result.watchInstances = nacosInstanceWatch(naming.Client(), native.GetParam(constant.RegistryGroupKey, constant.ServiceDiscoveryDefaultGroup))
	}
	discovery, err := extension.GetServiceDiscovery(native)
	if err != nil {
		return nil, err
	}
	result.discovery = discovery
	if native.Protocol == constant.ZookeeperKey {
		provider, ok := discovery.(interface{ ZkClient() *gxzk.ZookeeperClient })
		if !ok || provider.ZkClient() == nil {
			_ = discovery.Destroy()
			return nil, errors.New("ZooKeeper discovery session is unavailable")
		}
		result.zk = provider.ZkClient()
		result.watchInstances = zkInstanceWatch(result.zk, native.GetParam(constant.RegistryGroupKey, "services"))
		result.zkRoot = path.Join("/", native.GetParam(constant.MetadataReportGroupKey, "dubbo"))
	} else {
		if factory := extension.GetMetadataReportFactory(native.Protocol); factory != nil {
			result.report = factory.CreateMetadataReport(native.Clone())
		}
		if result.report == nil {
			_ = discovery.Destroy()
			return nil, fmt.Errorf("cannot initialize %s application metadata report", native.Protocol)
		}
	}
	return result, nil
}

func (r *applicationRegistry) GetURL() *common.URL { return r.url }
func (r *applicationRegistry) IsAvailable() bool   { return !r.destroyed.Load() }

func (r *applicationRegistry) Destroy() {
	if r.destroyed.Swap(true) {
		return
	}
	r.mu.Lock()
	for _, subscription := range r.subs {
		subscription.Stop()
		if r.report != nil {
			_ = r.report.RemoveServiceAppMappingListener(subscription.service, mappingGroup)
		}
	}
	clear(r.subs)
	r.mu.Unlock()
	_ = r.discovery.Destroy()
}

func (*applicationRegistry) Register(*common.URL) error   { return nil }
func (*applicationRegistry) UnRegister(*common.URL) error { return nil }

// The SDK calls Subscribe separately and the MCP cluster waits for the first
// usable directory notification within the tool deadline.
func (*applicationRegistry) LoadSubscribeInstances(*common.URL, registry.NotifyListener) error {
	return nil
}

func (r *applicationRegistry) Subscribe(url *common.URL, listener registry.NotifyListener) error {
	if r.watchInstances == nil {
		return errors.New("unsupported application discovery")
	}
	sub := &applicationSubscription{
		registry: r, listener: protectDirectory(listener), done: make(chan struct{}), service: url.Service(), matchKey: url.ServiceKey() + ":" + url.Protocol,
		listeners: make(map[string]*applicationInstanceListener), providers: make(map[string]applicationProviders),
	}
	r.mu.Lock()
	if r.destroyed.Load() {
		r.mu.Unlock()
		return fmt.Errorf("application registry is closed")
	}
	r.subs[listener] = sub
	r.mu.Unlock()
	if r.zk != nil {
		go sub.watchZKMapping()
		return nil
	}
	// The report can fail both to register its listener and to read the
	// initial mapping. Stop retrying as soon as a push supplies the mapping.
	err := retrySubscription(sub.done, func() error {
		r.mu.Lock()
		sub.mappingMu.Lock()
		seen := sub.mappingSeen
		sub.mappingMu.Unlock()
		if seen || r.subs[listener] != sub {
			r.mu.Unlock()
			return nil
		}
		apps, err := r.report.GetServiceAppMapping(sub.service, mappingGroup, sub)
		r.mu.Unlock()
		if err != nil {
			return err
		}
		if err := sub.updateApps(apps, true); err != nil {
			logger.Sugar().Debugw("MCP application providers unavailable", "service", sub.service, "error", err)
		}
		return nil
	})
	// Unsubscribe is normal shutdown. Returning an error makes the SDK
	// log the directory concurrently with its destruction.
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func (r *applicationRegistry) UnSubscribe(url *common.URL, listener registry.NotifyListener) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	sub := r.subs[listener]
	if sub == nil {
		return nil
	}
	sub.Stop()
	delete(r.subs, listener)
	if len(r.subs) == 0 && r.report != nil {
		return r.report.RemoveServiceAppMappingListener(url.Service(), mappingGroup)
	}
	return nil
}

func (r *applicationRegistry) readMetadata(instance registry.ServiceInstance) (*info.MetadataInfo, error) {
	fields := instance.GetMetadata()
	revision := fields[constant.ExportedServicesRevisionPropertyName]
	if revision == "" || revision == "0" {
		return nil, fmt.Errorf("application metadata revision is missing")
	}
	if fields[constant.MetadataStorageTypePropertyName] != constant.RemoteMetadataStorageType {
		// The pinned SDK assumes the advertised metadata service URL is valid.
		var params map[string]string
		if err := json.Unmarshal([]byte(fields[constant.MetadataServiceURLParamsPropertyName]), &params); err != nil {
			return nil, fmt.Errorf("decode local metadata service parameters: %w", err)
		}
		protocol := params[constant.ProtocolKey]
		if protocol != constant.DubboProtocol && protocol != constant.TriProtocol {
			return nil, fmt.Errorf("invalid local metadata service protocol %q", protocol)
		}
		port, err := strconv.ParseUint(params[constant.PortKey], 10, 16)
		if err != nil || port == 0 {
			return nil, fmt.Errorf("invalid local metadata service port %q", params[constant.PortKey])
		}
		return metadata.GetMetadataFromRpc(revision, instance)
	}
	app := instance.GetServiceName()
	if !validRegistrySegment(app) || !validRegistrySegment(revision) {
		return nil, fmt.Errorf("invalid application metadata identity")
	}
	if r.zk != nil {
		// Java Dubbo writes under /<group>/metadata/<app>/<revision>, while the
		// pinned SDK report reads /<group>/<app>/<revision> for Go providers.
		data, _, err := r.zk.GetContent(path.Join(r.zkRoot, "metadata", app, revision))
		if errors.Is(err, zk.ErrNoNode) {
			data, _, err = r.zk.GetContent(path.Join(r.zkRoot, app, revision))
		}
		if err != nil {
			return nil, err
		}
		var result info.MetadataInfo
		if err := json.Unmarshal(data, &result); err != nil {
			return nil, err
		}
		return &result, nil
	}
	return r.report.GetAppMetadata(app, revision)
}

func validRegistrySegment(value string) bool {
	return value != "" && value != "." && value != ".." && !strings.Contains(value, "/")
}

type applicationSubscription struct {
	registry *applicationRegistry
	listener registry.NotifyListener
	service  string
	matchKey string

	mappingMu   sync.Mutex
	mappingSeen bool
	listeners   map[string]*applicationInstanceListener

	mu        sync.Mutex
	providers map[string]applicationProviders
	stopped   bool
	done      chan struct{}
}

type applicationProviders struct {
	observedAt time.Time
	urls       []*common.URL
	retry      *time.Timer
}

func (s *applicationSubscription) OnEvent(event observer.Event) error {
	mapping, ok := event.(*registry.ServiceMappingChangeEvent)
	if !ok {
		return nil
	}
	return s.updateApps(mapping.GetServiceNames(), false)
}

func (s *applicationSubscription) Stop() {
	s.mappingMu.Lock()
	defer s.mappingMu.Unlock()
	s.mu.Lock()
	if s.done != nil && !s.stopped {
		close(s.done)
	}
	s.stopped = true
	for _, group := range s.providers {
		if group.retry != nil {
			group.retry.Stop()
		}
	}
	clear(s.providers)
	s.mu.Unlock()
	for _, l := range s.listeners {
		l.stop()
	}
	clear(s.listeners)
}

func (s *applicationSubscription) updateApps(names *gxset.HashSet, initial bool) error {
	s.mappingMu.Lock()
	defer s.mappingMu.Unlock()
	if initial && s.mappingSeen {
		return nil
	}
	s.mappingSeen = true
	apps := make(map[string]struct{})
	if names != nil {
		for _, name := range names.Values() {
			if app, ok := name.(string); ok && validRegistrySegment(app) {
				apps[app] = struct{}{}
			}
		}
	}
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return nil
	}
	for app, group := range s.providers {
		if _, ok := apps[app]; !ok {
			if group.retry != nil {
				group.retry.Stop()
			}
			delete(s.providers, app)
		}
	}
	for app := range apps {
		if _, ok := s.providers[app]; !ok {
			s.providers[app] = applicationProviders{}
		}
	}
	s.notifyLocked()
	s.mu.Unlock()

	// Closing a native watch can wait for a callback that needs s.mu.
	for app, l := range s.listeners {
		if _, active := apps[app]; !active {
			l.stop()
			delete(s.listeners, app)
		}
	}
	var errs []error
	for app := range apps {
		if err := s.watchApp(app, time.Second); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// mappingMu serializes installation with mapping changes. A failed subscription
// receives no instance events, so retry just that listener, never the RPC.
func (s *applicationSubscription) watchApp(app string, delay time.Duration) error {
	if s.listeners[app] != nil {
		return nil
	}
	l := &applicationInstanceListener{}
	s.listeners[app] = l
	refresh := func() error {
		observedAt := time.Now()
		return s.updateInstances(app, s.registry.discovery.GetInstances(app), observedAt)
	}
	stop, err := s.registry.watchInstances(app, func() { _ = refresh() })
	if err != nil {
		timer := time.AfterFunc(delay, func() {
			s.mappingMu.Lock()
			defer s.mappingMu.Unlock()
			if s.listeners[app] != l {
				return
			}
			delete(s.listeners, app)
			_ = s.watchApp(app, min(2*delay, 30*time.Second))
		})
		l.stop = func() { timer.Stop() }
		return err
	}
	l.stop = stop
	return refresh()
}

type applicationInstanceListener struct {
	stop func()
}

func (s *applicationSubscription) updateInstances(app string, instances []registry.ServiceInstance, observedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, active := s.providers[app]
	// A watch update can arrive while the initial instance list is in flight.
	if !active || s.stopped || observedAt.Before(current.observedAt) {
		return nil
	}
	if current.retry != nil {
		current.retry.Stop()
	}
	return s.resolveLocked(app, instances, observedAt, make(map[string]*info.ServiceInfo), time.Second)
}

// A revision can arrive after Naming announces the instance. Retry only the
// missing metadata for this snapshot, never the business invocation.
func (s *applicationSubscription) resolveLocked(app string, instances []registry.ServiceInstance, observedAt time.Time,
	services map[string]*info.ServiceInfo, delay time.Duration) error {
	var providers []*common.URL
	var errs []error
	retry := false
	for _, instance := range instances {
		if instance == nil || instance.GetServiceName() != app || !instance.IsEnable() || !instance.IsHealthy() {
			continue
		}
		if !validInstanceEndpoints(instance.GetMetadata()[constant.ServiceInstanceEndpoints]) {
			continue
		}
		revision := instance.GetMetadata()[constant.ExportedServicesRevisionPropertyName]
		service, known := services[revision]
		if !known {
			resolved, err := s.registry.readMetadata(instance)
			if err != nil {
				errs = append(errs, err)
				retry = retry || (revision != "" && revision != "0")
				continue
			}
			if resolved == nil || (resolved.App != "" && resolved.App != app) ||
				(resolved.Revision != "" && resolved.Revision != revision) {
				errs = append(errs, fmt.Errorf("metadata identity does not match %s revision %s", app, revision))
				retry = true
				continue
			}
			service = matchingService(resolved.Services, s.matchKey)
			services[revision] = service
		}
		// ToURLs overwrites the export's weight with the instance weight.
		if service != nil && meshresource.ProviderEnabled(service.Params[constant.EnabledKey], service.Params["disabled"], service.Params[constant.WeightKey]) {
			providers = append(providers, instance.ToURLs(service)...)
		}
	}
	group := applicationProviders{observedAt: observedAt, urls: providers}
	if retry {
		var timer *time.Timer
		timer = time.AfterFunc(delay, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.stopped || s.providers[app].retry != timer {
				return
			}
			_ = s.resolveLocked(app, instances, observedAt, services, min(2*delay, 30*time.Second))
		})
		group.retry = timer
	}
	s.providers[app] = group
	s.notifyLocked()
	return errors.Join(errs...)
}

// The SDK dereferences each decoded endpoint in ToURLs, including null
// elements. Only absent metadata and an explicit empty array use the main port.
func validInstanceEndpoints(raw string) bool {
	if raw == "" {
		return true
	}
	var endpoints []*registry.Endpoint
	if json.Unmarshal([]byte(raw), &endpoints) != nil || endpoints == nil {
		return false
	}
	for _, endpoint := range endpoints {
		if endpoint == nil || strings.TrimSpace(endpoint.Protocol) == "" || endpoint.Port < 1 || endpoint.Port > 65535 {
			return false
		}
	}
	return true
}

// Resolve once per revision. A registry may omit identity fields that
// are already encoded in the key. Do not mutate the SDK metadata cache.
func matchingService(services map[string]*info.ServiceInfo, matchKey string) *info.ServiceInfo {
	for key, raw := range services {
		if raw == nil {
			continue
		}
		id := &meshproto.ServiceInfo{Name: raw.Name, Group: raw.Group, Version: raw.Version, Protocol: raw.Protocol}
		if meshresource.NormalizeServiceIdentity(key, id) != nil || common.MatchKey(common.ServiceKey(id.Name, id.Group, id.Version), id.Protocol) != matchKey {
			continue
		}
		service := *raw
		service.Name, service.Group, service.Version, service.Protocol = id.Name, id.Group, id.Version, id.Protocol
		return &service
	}
	return nil
}

func (s *applicationSubscription) notifyLocked() {
	if s.stopped {
		return
	}
	var events []*registry.ServiceEvent
	for _, group := range s.providers {
		for _, provider := range group.urls {
			// NotifyAll only replaces invokers whose keys changed. Include the
			// effective export parameters even when the address is unchanged.
			events = append(events, &registry.ServiceEvent{
				Action: remoting.EventTypeAdd, Service: provider, KeyFunc: (*common.URL).String,
			})
		}
	}
	s.listener.NotifyAll(events, func() {})
}
