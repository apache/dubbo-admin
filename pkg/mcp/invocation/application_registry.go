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
	"dubbo.apache.org/dubbo-go/v3/registry/servicediscovery"
	"dubbo.apache.org/dubbo-go/v3/remoting"
	"github.com/dubbogo/go-zookeeper/zk"
	gxset "github.com/dubbogo/gost/container/set"
	gxzk "github.com/dubbogo/gost/database/kv/zk"
	"github.com/dubbogo/gost/gof/observer"

	"github.com/apache/dubbo-admin/pkg/core/logger"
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

// applicationRegistry adapts the pinned SDK's application discovery and metadata
// readers to the standard SDK directory. The stock application registry reads
// mappings and remote revisions through a process-wide default metadata report.
// Both reads here use the registry configured for this reference.
type applicationRegistry struct {
	url       *common.URL
	discovery registry.ServiceDiscovery
	report    report.MetadataReport
	zk        *gxzk.ZookeeperClient
	zkRoot    string
	destroyed atomic.Bool
	mu        sync.Mutex
	subs      map[registry.NotifyListener]*applicationSubscription
}

func newApplicationRegistry(url *common.URL) (registry.Registry, error) {
	native := url.Clone()
	native.Protocol = url.GetParam(applicationNativeProtocol, "")
	native.SetParam(constant.RegistryKey, native.Protocol)
	if native.Protocol == constant.NacosKey {
		native.SetParam(constant.ClientNameKey, nacosClientName(url.GetParam(constant.RegistryNamespaceKey, "")))
	}
	native.SetParam(constant.RegistryNamespaceKey, url.GetParam(nativeRegistryNamespace, ""))
	native.SetParam(constant.MetadataReportNamespaceKey, native.GetParam(constant.RegistryNamespaceKey, ""))
	if group := native.GetParam(constant.RegistryGroupKey, ""); group != "" {
		if native.GetParam(constant.MetadataReportGroupKey, "") == "" {
			native.SetParam(constant.MetadataReportGroupKey, group)
		}
	}
	native.SetParam(constant.TimeoutKey, native.GetParam(constant.RegistryTimeoutKey, constant.DefaultRegTimeout))
	factory := extension.GetMetadataReportFactory(native.Protocol)
	if factory == nil {
		return nil, fmt.Errorf("application metadata report for registry protocol %q is unavailable", native.Protocol)
	}
	discovery, err := extension.GetServiceDiscovery(native)
	if err != nil {
		return nil, err
	}
	metadataReport := factory.CreateMetadataReport(native.Clone())
	if metadataReport == nil {
		_ = discovery.Destroy()
		return nil, fmt.Errorf("cannot initialize %s application metadata report", native.Protocol)
	}
	result := &applicationRegistry{
		url: url, discovery: discovery, report: metadataReport,
		subs: make(map[registry.NotifyListener]*applicationSubscription),
	}
	if native.Protocol == constant.ZookeeperKey {
		var err error
		result.zk, err = gxzk.NewZookeeperClient("dubbo-admin-mcp-metadata", strings.Split(native.Location, ","), false,
			gxzk.WithZkTimeOut(native.GetParamDuration(constant.TimeoutKey, constant.DefaultRegTimeout)))
		if err != nil {
			_ = discovery.Destroy()
			return nil, err
		}
		result.zkRoot = path.Join("/", native.GetParam(constant.MetadataReportGroupKey, "dubbo"))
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
		_ = r.report.RemoveServiceAppMappingListener(subscription.service, mappingGroup)
	}
	clear(r.subs)
	r.mu.Unlock()
	_ = r.discovery.Destroy()
	if r.zk != nil {
		r.zk.Close()
	}
}

func (*applicationRegistry) Register(*common.URL) error   { return nil }
func (*applicationRegistry) UnRegister(*common.URL) error { return nil }

// The SDK calls Subscribe separately and the MCP cluster waits for the first
// usable directory notification within the tool deadline.
func (*applicationRegistry) LoadSubscribeInstances(*common.URL, registry.NotifyListener) error {
	return nil
}

func (r *applicationRegistry) Subscribe(url *common.URL, listener registry.NotifyListener) error {
	sub := &applicationSubscription{
		registry: r, listener: listener, service: url.Service(), matchKey: url.ServiceKey() + ":" + url.Protocol,
		watched: make(map[string]bool), providers: make(map[string]applicationProviders),
	}
	r.mu.Lock()
	if r.destroyed.Load() {
		r.mu.Unlock()
		return fmt.Errorf("application registry is closed")
	}
	r.subs[listener] = sub
	apps, err := r.report.GetServiceAppMapping(sub.service, mappingGroup, sub)
	r.mu.Unlock()
	if err != nil {
		// GetServiceAppMapping registers the change listener before the read.
		// A service that has not registered yet can still notify this reference.
		logger.Sugar().Debugw("MCP application mapping unavailable", "service", url.Service(), "error", err)
	}
	return sub.updateApps(apps, true)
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
	if len(r.subs) == 0 {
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
		if err == nil {
			var result info.MetadataInfo
			if err := json.Unmarshal(data, &result); err != nil {
				return nil, err
			}
			return &result, nil
		}
		if !errors.Is(err, zk.ErrNoNode) {
			return nil, err
		}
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
	watched     map[string]bool

	mu        sync.Mutex
	providers map[string]applicationProviders
	stopped   bool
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
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped = true
	for _, group := range s.providers {
		if group.retry != nil {
			group.retry.Stop()
		}
	}
	clear(s.providers)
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

	var errs []error
	for app := range apps {
		if !s.watched[app] {
			listener := &applicationInstanceListener{
				ServiceInstancesChangedListener: servicediscovery.NewServiceInstancesChangedListener("", gxset.NewSet(app)),
				sub:                             s,
			}
			if err := s.registry.discovery.AddListener(listener); err != nil {
				errs = append(errs, err)
				continue
			}
			s.watched[app] = true
		}
		observedAt := time.Now()
		if err := s.updateInstances(app, s.registry.discovery.GetInstances(app), observedAt); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

type applicationInstanceListener struct {
	registry.ServiceInstancesChangedListener
	sub *applicationSubscription
}

func (l *applicationInstanceListener) OnEvent(event observer.Event) error {
	change, ok := event.(*registry.ServiceInstancesChangedEvent)
	if !ok {
		return nil
	}
	return l.sub.updateInstances(change.ServiceName, change.Instances, change.Timestamp)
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
	return s.resolveLocked(app, instances, observedAt, make(map[string]*info.MetadataInfo), time.Second)
}

// A revision can arrive after Naming announces the instance. Retry only the
// missing metadata for this snapshot, never the business invocation.
func (s *applicationSubscription) resolveLocked(app string, instances []registry.ServiceInstance, observedAt time.Time,
	metadataByRevision map[string]*info.MetadataInfo, delay time.Duration) error {
	var providers []*common.URL
	var errs []error
	retry := false
	for _, instance := range instances {
		if instance == nil || instance.GetServiceName() != app || !instance.IsEnable() || !instance.IsHealthy() {
			continue
		}
		revision := instance.GetMetadata()[constant.ExportedServicesRevisionPropertyName]
		resolved := metadataByRevision[revision]
		if resolved == nil {
			var err error
			resolved, err = s.registry.readMetadata(instance)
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
			metadataByRevision[revision] = resolved
		}
		if service := resolved.Services[s.matchKey]; service != nil && service.GetMatchKey() == s.matchKey {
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
			_ = s.resolveLocked(app, instances, observedAt, metadataByRevision, min(2*delay, 30*time.Second))
		})
		group.retry = timer
	}
	s.providers[app] = group
	s.notifyLocked()
	return errors.Join(errs...)
}

func (s *applicationSubscription) notifyLocked() {
	if s.stopped {
		return
	}
	var events []*registry.ServiceEvent
	for _, group := range s.providers {
		for _, provider := range group.urls {
			events = append(events, &registry.ServiceEvent{Action: remoting.EventTypeAdd, Service: provider})
		}
	}
	s.listener.NotifyAll(events, func() {})
}
