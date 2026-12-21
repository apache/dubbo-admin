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

	"github.com/stretchr/testify/require"

	"dubbo.apache.org/dubbo-go/v3/common"
	"dubbo.apache.org/dubbo-go/v3/common/constant"
	"dubbo.apache.org/dubbo-go/v3/common/extension"
	"dubbo.apache.org/dubbo-go/v3/metadata/info"
	"dubbo.apache.org/dubbo-go/v3/metadata/mapping"
	"dubbo.apache.org/dubbo-go/v3/metadata/report"
	"dubbo.apache.org/dubbo-go/v3/registry"
	gxset "github.com/dubbogo/gost/container/set"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/config/discovery"
)

type fixedDiscovery struct {
	registry.ServiceDiscovery
	instance  registry.ServiceInstance
	destroyed atomic.Int32
	listens   atomic.Int32
}

func (d *fixedDiscovery) Destroy() error { d.destroyed.Add(1); return nil }
func (d *fixedDiscovery) AddListener(registry.ServiceInstancesChangedListener) error {
	if d.listens.Add(1) == 1 {
		return errors.New("naming unavailable")
	}
	return nil
}
func (d *fixedDiscovery) GetInstances(string) []registry.ServiceInstance {
	return []registry.ServiceInstance{d.instance}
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
	return info.NewMetadataInfoWithParams(app, rev, map[string]*info.ServiceInfo{
		r.service + ":tri": {Params: map[string]string{"methods": "Call", "interface": r.service}},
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
		return newApplicationRegistry(url)
	})
	t.Cleanup(func() { extension.SetRegistry(applicationRegistryProtocol, newApplicationRegistry) })
	cfg := &discovery.Config{ID: name, Type: discovery.Nacos2, Address: discovery.AddressConfig{Registry: "nacos://127.0.0.1:8848"}}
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
