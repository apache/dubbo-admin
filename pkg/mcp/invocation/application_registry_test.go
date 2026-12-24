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
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"dubbo.apache.org/dubbo-go/v3/common"
	"dubbo.apache.org/dubbo-go/v3/common/constant"
	"dubbo.apache.org/dubbo-go/v3/common/extension"
	"dubbo.apache.org/dubbo-go/v3/metadata/info"
	"dubbo.apache.org/dubbo-go/v3/metadata/mapping"
	"dubbo.apache.org/dubbo-go/v3/metadata/report"
	"dubbo.apache.org/dubbo-go/v3/protocol/invocation"
	"dubbo.apache.org/dubbo-go/v3/registry"
	gxset "github.com/dubbogo/gost/container/set"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	"github.com/stretchr/testify/require"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/config/discovery"
)

type fixedDiscovery struct {
	registry.ServiceDiscovery
	instance  registry.ServiceInstance
	extra     []registry.ServiceInstance
	destroyed atomic.Int32
	listens   atomic.Int32
	refresh   func()
}

func (d *fixedDiscovery) Destroy() error { d.destroyed.Add(1); return nil }
func (d *fixedDiscovery) watch(_ string, refresh func()) (func(), error) {
	if d.listens.Add(1) == 1 {
		return nil, errors.New("naming unavailable")
	}
	d.refresh = refresh
	return func() {}, nil
}
func (d *fixedDiscovery) GetInstances(string) []registry.ServiceInstance {
	return append([]registry.ServiceInstance{d.instance}, d.extra...)
}

type delayedReport struct {
	report.MetadataReport
	service                  string
	creates, mappings, reads atomic.Int32
}

func (r *delayedReport) CreateMetadataReport(*common.URL) report.MetadataReport {
	if r.creates.Add(1) == 1 {
		return nil
	}
	return r
}
func (r *delayedReport) GetServiceAppMapping(string, string, mapping.MappingListener) (*gxset.HashSet, error) {
	if r.mappings.Add(1) == 1 {
		return nil, errors.New("mapping subscription unavailable")
	}
	return gxset.NewSet("orders"), nil
}
func (r *delayedReport) RemoveServiceAppMappingListener(string, string) error { return nil }
func (r *delayedReport) GetAppMetadata(app, rev string) (*info.MetadataInfo, error) {
	if r.reads.Add(1) == 1 {
		return nil, errors.New("revision not published yet")
	}
	params := map[string]string{"methods": "Call", "interface": r.service}
	switch rev {
	case "disabled":
		params[constant.EnabledKey] = "false"
	case "weight-zero":
		params[constant.WeightKey] = "0"
	case "timeout":
		params["Call.timeout"] = "1000ms"
	case "invalid-method-policy":
		params["Call.loadbalance"] = "missing-strategy"
	}
	return info.NewMetadataInfoWithParams(app, rev, map[string]*info.ServiceInfo{
		r.service + ":tri": {Params: params},
	}), nil
}

func TestApplicationReferenceRecoversWithoutNewRegistryEvent(t *testing.T) {
	const stub = "mcp-delayed-revision"
	name := fmt.Sprintf("demo.Order%d", time.Now().UnixNano())
	provider, port := startAttemptProvider(t, name, constant.TriProtocol)
	source := &fixedDiscovery{instance: &registry.DefaultServiceInstance{
		ServiceName: "orders", Host: "127.0.0.1", Port: port, Healthy: true, Enable: true, Weight: 100,
		Metadata: map[string]string{constant.ExportedServicesRevisionPropertyName: "r1", constant.MetadataStorageTypePropertyName: constant.RemoteMetadataStorageType, constant.ServiceInstanceEndpoints: "[]"},
	}}
	metadata := &delayedReport{service: name}
	extension.SetServiceDiscovery(stub, func(*common.URL) (registry.ServiceDiscovery, error) { return source, nil })
	extension.SetMetadataReportFactory(stub, func() report.MetadataReportFactory { return metadata })
	extension.SetRegistry(applicationRegistryProtocol, func(url *common.URL) (registry.Registry, error) {
		url.SetParam(applicationNativeProtocol, stub)
		reg, err := newApplicationRegistry(url)
		if err == nil {
			reg.(*applicationRegistry).watchInstances = source.watch
		}
		return reg, err
	})
	t.Cleanup(func() { extension.SetRegistry(applicationRegistryProtocol, newApplicationRegistry) })
	cfg := &discovery.Config{ID: name, Type: discovery.Zookeeper, Address: discovery.AddressConfig{Registry: "zookeeper://127.0.0.1:8848"}}
	op := &meshproto.MCPOperation{ServiceName: name, MethodName: "Call", Protocol: constant.TriProtocol, ParameterTypes: []string{"java.lang.String"}}
	consumer := NewClient()
	call := func() (any, error) {
		return consumer.Call(context.Background(), "mesh", cfg, constant.RegistryTypeService, op, []any{"hello"}, 6*time.Second)
	}
	_, err := call()
	require.ErrorContains(t, err, "metadata report")
	require.EqualValues(t, 1, source.destroyed.Load())
	require.Empty(t, consumer.refs)
	require.Zero(t, provider.attempts.Load())

	// Mapping, instance subscription and revision lookup each fail once.
	// No registry event follows and the match key is the sole protocol source.
	value, err := call()
	require.NoError(t, err)
	require.Equal(t, "ok hello", value)
	require.EqualValues(t, 2, metadata.creates.Load())
	require.EqualValues(t, 2, metadata.mappings.Load())
	require.EqualValues(t, 2, source.listens.Load())
	require.EqualValues(t, 2, metadata.reads.Load())
	require.EqualValues(t, 1, provider.attempts.Load())

	// The same address stays registered through all of these revisions.
	// An unchanged export reuses its invoker, a disabled one must not.
	require.Len(t, consumer.refs, 1)
	var safe *safeInvoker
	for _, ref := range consumer.refs {
		safe = ref.options.GetInvoker().(*safeInvoker)
	}
	defer safe.Destroy()
	rpc := invocation.NewRPCInvocation("Call", nil, nil)
	before := safe.list(rpc)
	require.Len(t, before, 1)
	source.refresh()
	require.Same(t, before[0], safe.list(rpc)[0])
	// A bad sibling must neither mask a valid provider nor create an invoker.
	valid := source.instance
	bad := &registry.DefaultServiceInstance{ServiceName: "orders", Host: "127.0.0.1", Port: port, Healthy: true, Enable: true, Weight: 100,
		Metadata: map[string]string{constant.ExportedServicesRevisionPropertyName: "r1", constant.MetadataStorageTypePropertyName: constant.RemoteMetadataStorageType, constant.ServiceInstanceEndpoints: "[null]"}}
	source.instance, source.extra = bad, []registry.ServiceInstance{valid}
	source.refresh()
	require.Len(t, safe.list(rpc), 1)
	require.Same(t, before[0], safe.list(rpc)[0])
	source.extra = nil
	for _, raw := range []string{"[null]", "[", "null", `[{"protocol":"tri","port":65536}]`, `[{"port":1234}]`} {
		bad.Metadata[constant.ServiceInstanceEndpoints] = raw
		source.refresh()
		require.Empty(t, safe.list(rpc), raw)
	}
	_, err = call()
	require.ErrorContains(t, err, "not-executed")
	require.EqualValues(t, 1, provider.attempts.Load())
	source.instance = valid
	for _, rev := range []string{"disabled", "weight-zero", "invalid-method-policy"} {
		source.instance.GetMetadata()[constant.ExportedServicesRevisionPropertyName] = rev
		source.refresh()
		_, err = call()
		require.ErrorContains(t, err, "not-executed")
		require.EqualValues(t, 1, provider.attempts.Load())
	}
	source.instance.GetMetadata()[constant.ExportedServicesRevisionPropertyName] = "restored"
	source.refresh()
	value, err = call()
	require.NoError(t, err)
	require.Equal(t, "ok hello", value)
	require.EqualValues(t, 2, provider.attempts.Load())

	checkInFlightUpdate(t, provider, func() (any, error) {
		return consumer.Call(context.Background(), "mesh", cfg, constant.RegistryTypeService, op, []any{"slow"}, 2*time.Second)
	}, func() {
		source.instance.GetMetadata()[constant.ExportedServicesRevisionPropertyName] = "timeout"
		source.refresh()
	})
	after := safe.list(rpc)
	require.Len(t, after, 1)
	require.Equal(t, "1000ms", after[0].GetURL().GetMethodParam("Call", constant.TimeoutKey, ""))
}

func TestMatchingServiceFillsMissingIdentityWithoutChangingSDKMetadata(t *testing.T) {
	const key = "retail/demo.Orders:1.0.0:tri"
	raw := &info.ServiceInfo{Params: map[string]string{"methods": "getOrder"}}
	services := map[string]*info.ServiceInfo{key: raw}
	service := matchingService(services, key)
	require.NotNil(t, service)
	require.Equal(t, key, service.GetMatchKey())
	require.Empty(t, raw.Protocol)
	require.Empty(t, raw.Name)
	raw.Protocol = constant.DubboProtocol
	require.Nil(t, matchingService(services, key))
}

type trackedNaming struct {
	namingSnapshot
	watches map[string]*vo.SubscribeParam
}

func (n *trackedNaming) Subscribe(p *vo.SubscribeParam) error {
	n.watches[p.ServiceName] = p
	return nil
}

func (n *trackedNaming) Unsubscribe(p *vo.SubscribeParam) error {
	if n.watches[p.ServiceName] == p {
		delete(n.watches, p.ServiceName)
	}
	return nil
}

func TestConcurrentApplicationMappingAndInstanceChanges(t *testing.T) {
	naming := &trackedNaming{watches: make(map[string]*vo.SubscribeParam)}
	sub := &applicationSubscription{
		registry: &applicationRegistry{discovery: &fixedDiscovery{}, watchInstances: nacosInstanceWatch(naming, "retail")},
		listener: make(nacosEvents), listeners: make(map[string]*applicationInstanceListener), providers: make(map[string]applicationProviders),
	}
	require.NoError(t, sub.updateApps(gxset.NewSet("orders"), true))
	watch := naming.watches["orders"]
	require.NotNil(t, watch)
	require.Equal(t, "retail", watch.GroupName)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 100 {
			watch.SubscribeCallback(nil, nil)
		}
	}()
	for range 20 {
		require.NoError(t, sub.updateApps(gxset.NewSet("orders", "other"), false))
		require.Len(t, naming.watches, 2)
		require.NoError(t, sub.updateApps(gxset.NewSet("orders"), false))
		require.Len(t, naming.watches, 1)
	}
	<-done
	require.Same(t, watch, naming.watches["orders"])
	sub.Stop()
	require.Empty(t, naming.watches)
}

func TestUnsubscribeStopsMappingRetryWithoutSubscriptionError(t *testing.T) {
	metadata := &delayedReport{}
	r := &applicationRegistry{report: metadata, watchInstances: (&fixedDiscovery{}).watch, subs: make(map[registry.NotifyListener]*applicationSubscription)}
	u, err := common.NewURL("tri://127.0.0.1:20880/demo.Order")
	require.NoError(t, err)
	listener := make(nacosEvents)
	done := make(chan error, 1)
	go func() { done <- r.Subscribe(u, listener) }()
	require.Eventually(t, func() bool { return metadata.mappings.Load() == 1 }, time.Second, time.Millisecond)
	require.NoError(t, r.UnSubscribe(u, listener))
	require.NoError(t, <-done)
}
