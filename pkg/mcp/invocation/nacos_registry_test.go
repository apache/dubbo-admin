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
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dubbo.apache.org/dubbo-go/v3/common/constant"
	"dubbo.apache.org/dubbo-go/v3/metadata/info"
	"dubbo.apache.org/dubbo-go/v3/registry"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	"github.com/stretchr/testify/require"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/config/discovery"
	"github.com/apache/dubbo-admin/pkg/core/clients"
)

func TestPlatformNacosReferenceScope(t *testing.T) {
	addr, err := url.Parse("nacos://127.0.0.1:8848")
	require.NoError(t, err)
	for _, mode := range []string{constant.RegistryTypeInterface, constant.RegistryTypeService} {
		key := referenceKey{mesh: "mesh", registryURL: addr.String(), mode: mode, protocol: constant.TriProtocol}
		scopes := map[string]bool{}
		for _, platform := range []discovery.PlatformNacos{
			{Namespace: "blue", Group: "orders"},
			{Namespace: "blue", Group: "other"},
			{Namespace: "green", Group: "orders"},
			{Namespace: "blue", Group: "orders", Auth: true},
		} {
			key.platform = platform
			opts, err := registryOptions(addr, key)
			require.NoError(t, err)
			cfg := registry.NewOptions(opts...).Registry
			require.Equal(t, platform.Namespace, cfg.Params[nativeRegistryNamespace])
			require.Equal(t, platform.Group, cfg.Group)
			require.NotContains(t, scopes, cfg.Namespace, "registry shared between Nacos scopes")
			scopes[cfg.Namespace] = true
		}
	}
}

func TestPlatformNacosInvocationScope(t *testing.T) {
	addr := os.Getenv("DUBBO_ADMIN_E2E_NACOS_ADDR")
	namespace := os.Getenv("DUBBO_ADMIN_E2E_NACOS_NAMESPACE")
	if addr == "" || namespace == "" {
		t.Skip("set a disposable Nacos address and non-default namespace")
	}
	if _, host, ok := strings.Cut(addr, "://"); ok {
		addr = host
	}
	cfg := &discovery.Config{Type: discovery.Nacos2, ID: "platform", Address: discovery.AddressConfig{Registry: "nacos://" + addr}}
	scope := discovery.PlatformNacos{Group: "MCP_ORDERS", Namespace: namespace, Auth: os.Getenv("DUBBO_TEST_NACOS_AUTH") == "1"}
	cfg.Properties.PlatformNacos = &scope
	service := fmt.Sprintf("demo.Platform%d", time.Now().UnixNano())
	app, revision := "app-"+service, "rev-"+service
	target, port := startAttemptProvider(t, service, constant.TriProtocol)
	// A second endpoint advertises the same service in the wrong scopes.
	var other atomic.Int32
	decoy := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		other.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	decoy.Config.Protocols = new(http.Protocols)
	decoy.Config.Protocols.SetUnencryptedHTTP2(true)
	decoy.Start()
	defer decoy.Close()
	wrongPort := decoy.Listener.Addr().(*net.TCPAddr).Port
	metadata, err := json.Marshal(info.NewMetadataInfoWithParams(app, revision, map[string]*info.ServiceInfo{
		service + ":tri": {Name: service, Protocol: constant.TriProtocol, Params: map[string]string{"interface": service, "methods": "Call"}},
	}))
	require.NoError(t, err)
	for _, ns := range []string{"", namespace} {
		registration := *cfg
		p := scope
		p.Namespace = ns
		registration.Properties.PlatformNacos = &p
		config, naming, err := clients.PlatformNacosClients(&registration)
		require.NoError(t, err)
		t.Cleanup(config.CloseClient)
		t.Cleanup(naming.CloseClient)
		for _, param := range []vo.ConfigParam{
			{DataId: service, Group: mappingGroup, Content: app},
			{DataId: app, Group: revision, Content: string(metadata)},
		} {
			ok, err := config.PublishConfig(param)
			require.NoError(t, err)
			require.True(t, ok)
			t.Cleanup(func() { _, _ = config.DeleteConfig(param) })
		}
		for _, group := range []string{"DEFAULT_GROUP", scope.Group} {
			selected := wrongPort
			if ns == scope.Namespace && group == scope.Group {
				selected = port
			}
			for name, fields := range map[string]map[string]string{
				"providers:" + service + "::": {"interface": service, "protocol": constant.TriProtocol, "methods": "Call"},
				app:                           {constant.ExportedServicesRevisionPropertyName: revision, constant.MetadataStorageTypePropertyName: constant.RemoteMetadataStorageType, constant.ServiceInstanceEndpoints: "[]"},
			} {
				ok, err := naming.RegisterInstance(vo.RegisterInstanceParam{ServiceName: name, GroupName: group, Ip: "127.0.0.1", Port: uint64(selected), Weight: 1, Enable: true, Healthy: true, Ephemeral: true, Metadata: fields})
				require.NoError(t, err)
				require.True(t, ok)
			}
		}
	}
	op := &meshproto.MCPOperation{ServiceName: service, MethodName: "Call", Protocol: constant.TriProtocol, ParameterTypes: []string{"java.lang.String"}}
	consumer := NewClient()
	// Stop the consumers before removing the mappings they subscribe to.
	t.Cleanup(func() {
		for _, ref := range consumer.refs {
			ref.options.GetInvoker().Destroy()
		}
	})
	for i, mode := range []string{constant.RegistryTypeInterface, constant.RegistryTypeService} {
		value, err := consumer.Call(context.Background(), "platform", cfg, mode, op, []any{"hello"}, 6*time.Second)
		require.NoError(t, err, mode)
		require.Equal(t, "ok hello", value)
		require.EqualValues(t, i+1, target.attempts.Load(), mode)
		require.Zero(t, other.Load(), mode)
	}
}
