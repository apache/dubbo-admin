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

package zk

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/apache/dubbo-admin/pkg/config/discovery"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
)

func TestZKConfigResourcesAcceptOnlyGroupedRulePaths(t *testing.T) {
	const (
		mesh = "test-mesh"
		name = "demo.affinity-router"
	)

	upsert := toUpsertZKConfigResource(mesh, "/dubbo/config/dubbo/"+name, "rule-content")
	require.NotNil(t, upsert)
	upsertConfig, ok := upsert.(*meshresource.ZKConfigResource)
	require.True(t, ok)
	require.Equal(t, name, upsertConfig.Name)
	require.Equal(t, "rule-content", upsertConfig.Spec.NodeData)

	deleted := toDeleteZKConfigResource(mesh, "/dubbo/config/dubbo/"+name)
	require.NotNil(t, deleted)
	deleteConfig, ok := deleted.(*meshresource.ZKConfigResource)
	require.True(t, ok)
	require.Equal(t, name, deleteConfig.Name)

	for _, path := range []string{
		"/dubbo/config/" + name,
		"/dubbo/config/dubbo",
		"/dubbo/config/other/" + name,
		"/dubbo/config/dubbo/",
	} {
		require.Nil(t, toUpsertZKConfigResource(mesh, path, "rule-content"), path)
		require.Nil(t, toDeleteZKConfigResource(mesh, path), path)
	}
}

func TestZKMetadataKeys(t *testing.T) {
	const mesh = "test"
	// PostgreSQL counts characters, including the mesh and separator.
	path := "/dubbo/metadata/demo/provider/"
	path += strings.Repeat("长", 255-len(mesh)-1-len(path))
	original := toUpsertZKMetadataResource(mesh, path, "v1")
	require.Equal(t, mesh+"/"+path, original.ResourceKey())

	long := path + "1"
	first := toUpsertZKMetadataResource(mesh, long, "v1").(*meshresource.ZKMetadataResource)
	require.LessOrEqual(t, utf8.RuneCountInString(first.ResourceKey()), 255)
	require.Equal(t, long, first.Spec.NodePath)
	require.Equal(t, "v1", first.Spec.NodeData)
	require.Equal(t, first.ResourceKey(), toUpsertZKMetadataResource(mesh, long, "v2").ResourceKey())
	require.NotEqual(t, first.ResourceKey(), toUpsertZKMetadataResource(mesh, path+"2", "v1").ResourceKey())
	require.NotEqual(t, first.ResourceKey(), toUpsertZKMetadataResource("other", long, "v1").ResourceKey())

	deleted := toDeleteZKMetadataResource(mesh, long).(*meshresource.ZKMetadataResource)
	require.Equal(t, first.ResourceKey(), deleted.ResourceKey())
	require.Equal(t, long, deleted.Spec.NodePath)
}

func TestZKServiceMetadataKeys(t *testing.T) {
	const mesh = "test"
	const service = "org.example.catalog.OrderService"
	app := strings.Repeat("a", 220)
	params := fmt.Sprintf(`{"interface":%q,"application":%q,"version":"1.0","group":"retail"}`, service, app)
	definition := fmt.Sprintf(`{"canonicalName":%q,"parameters":%s}`, service, params)
	provider := meshresource.ToServiceProviderMetadataRes(mesh, definition).(*meshresource.ServiceProviderMetadataResource)
	consumer := meshresource.ToServiceConsumerMetadataByRawData(mesh, params).(*meshresource.ServiceConsumerMetadataResource)
	require.LessOrEqual(t, len(provider.ResourceKey()), 255)
	require.LessOrEqual(t, len(consumer.ResourceKey()), 255)
	require.Equal(t, app, provider.Spec.ProviderAppName)
	require.Equal(t, app, consumer.Spec.ConsumerAppName)
	require.Equal(t, service, provider.Spec.ServiceName)
	require.Equal(t, service, consumer.Spec.ServiceName)
	require.Equal(t, provider.ResourceKey(), meshresource.ToServiceProviderMetadataRes(mesh, definition).ResourceKey())
	require.NotEqual(t, provider.ResourceKey(), meshresource.ToServiceProviderMetadataRes(mesh, strings.ReplaceAll(definition, app, app+"b")).ResourceKey())
}

func TestZKMetadataEventNameKeepsTimestamp(t *testing.T) {
	const prefix = "1700000000000000000-"
	require.Equal(t, prefix+"event", meshresource.ZKMetadataName("mesh", prefix, "event"))
	long := strings.Repeat("a", 240)
	name := meshresource.ZKMetadataName("mesh", prefix, long)
	require.True(t, strings.HasPrefix(name, prefix))
	require.LessOrEqual(t, len("mesh/"+name), 255)
	require.NotEqual(t, name, meshresource.ZKMetadataName("mesh", prefix, long+"2"))
}

func TestRegistryInstanceKeysMatchAcrossSources(t *testing.T) {
	const mesh = "test"
	for _, length := range []int{235, 236} {
		app := strings.Repeat("应", length)
		raw := fmt.Sprintf(`{"name":%q,"address":"127.0.0.1","port":20880,"payload":{"metadata":{"dubbo.endpoints":"[]"}}}`, app)
		rpc := toUpsertRPCInstanceResource(mesh, "", raw).(*meshresource.RPCInstanceResource)
		rt := meshresource.NewRuntimeInstanceResourceWithAttributes("pod", mesh)
		rt.Spec.AppName, rt.Spec.Ip, rt.Spec.RpcPort = app, "127.0.0.1", 20880
		name := app + "127.0.0.1:20880"
		key := meshresource.RegistryResourceKey(mesh, name)
		require.LessOrEqual(t, utf8.RuneCountInString(key), 255)
		require.Equal(t, key, rpc.ResourceKey())
		// A delete may have only the endpoint name, without a parsed spec.
		require.Equal(t, key, meshresource.NewRPCInstanceResourceWithAttributes(name, mesh).ResourceKey())
		require.Equal(t, name, rpc.Spec.Name)
		for _, instance := range []*meshresource.InstanceResource{meshresource.FromRPCInstance(rpc), meshresource.FromRuntimeInstance(rt)} {
			require.Equal(t, key, instance.ResourceKey())
			require.Equal(t, name, instance.Spec.Name)
		}
	}
}

func TestZKMetadataKeyIncludesMeshAndTimestamp(t *testing.T) {
	const prefix = "1700000000000000000-"
	mesh := strings.Repeat("界", 199)
	cfg := discovery.Config{Type: discovery.Zookeeper, ID: mesh, Name: "zookeeper", Address: discovery.AddressConfig{Registry: "zookeeper://127.0.0.1:2181"}}
	require.NoError(t, cfg.Validate())
	long := strings.Repeat("x", 300)
	name := meshresource.ZKMetadataName(mesh, prefix, long)
	require.True(t, strings.HasPrefix(name, prefix+"zk:"))
	require.LessOrEqual(t, utf8.RuneCountInString(mesh+"/"+name), 255)
	require.NotEqual(t, name, meshresource.ZKMetadataName(mesh, prefix, long+"y"))
	cfg.ID += "x"
	require.Error(t, cfg.Validate())
}

func TestZKApplicationRevisionPaths(t *testing.T) {
	const data = `{"app":"orders","revision":"r1","services":{"demo.Orders:tri":{}}}`
	long := strings.Repeat("a", 255)
	for _, path := range []string{"/dubbo/metadata/orders/r1", "/dubbo/orders/r1", "/dubbo/" + long + "/r1", "/dubbo/demo.Orders/providers/" + long} {
		added := toUpsertZKMetadataResource("mesh", path, data)
		deleted := toDeleteZKMetadataResource("mesh", path)
		require.NotNil(t, added, path)
		require.NotNil(t, deleted, path)
		require.Equal(t, added.ResourceKey(), deleted.ResourceKey())
		require.LessOrEqual(t, len(added.ResourceKey()), 255)
		require.Equal(t, path, added.(*meshresource.ZKMetadataResource).Spec.NodePath)
		require.Equal(t, path, deleted.(*meshresource.ZKMetadataResource).Spec.NodePath)
	}
	for _, path := range []string{
		"/dubbo/mapping/demo.Orders", "/dubbo/config/dubbo", "/dubbo/metadata/orders",
		"/dubbo/demo.Orders/providers", "/dubbo/demo.Orders/consumers",
		"/dubbo/demo.Orders/routers", "/dubbo/demo.Orders/configurators",
		"/dubbo/orders/", "/other/orders/r1",
	} {
		require.Nil(t, toUpsertZKMetadataResource("mesh", path, data), path)
		require.Nil(t, toDeleteZKMetadataResource("mesh", path), path)
	}
}

func TestZKGoRevisionIgnoresUnrelatedData(t *testing.T) {
	for _, data := range []string{"", "127.0.0.1", "{}", `{"name":"foo"}`, `{"services":"not metadata"}`} {
		require.Nil(t, toUpsertZKMetadataResource("mesh", "/dubbo/orders/other", data), data)
	}
}
