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
	"github.com/nacos-group/nacos-sdk-go/v2/clients/naming_client"
	"github.com/nacos-group/nacos-sdk-go/v2/model"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/config/discovery"
	"github.com/apache/dubbo-admin/pkg/core/clients"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/discovery/nacos2"
	"github.com/apache/dubbo-admin/pkg/discovery/nacos2/listerwatcher"
)

type namingSnapshot struct {
	naming_client.INamingClient
	instances []model.Instance
}

func (n namingSnapshot) SelectAllInstances(vo.SelectAllInstancesParam) ([]model.Instance, error) {
	return n.instances, nil
}
func (n namingSnapshot) Subscribe(param *vo.SubscribeParam) error {
	param.SubscribeCallback(n.instances, nil)
	return nil
}

func TestProviderNamingFiltersSnapshotsAndNotificationsBeforeRounding(t *testing.T) {
	source := namingSnapshot{instances: []model.Instance{
		{Port: 1, Enable: true, Healthy: true, Weight: 0.1, Metadata: map[string]string{"id": "original"}},
		{Port: 2, Enable: true, Healthy: true, Weight: 0},
		{Port: 3, Enable: true, Healthy: false, Weight: 1},
		{Port: 4, Enable: false, Healthy: true, Weight: 1},
		{Port: 5, Enable: true, Healthy: true, Weight: 1, Metadata: map[string]string{"dubbo.apache.org/pod-uid": "managed"}},
	}}
	for _, platform := range []bool{true, false} {
		naming := &providerNamingClient{INamingClient: source, platform: platform}
		expected := []model.Instance{source.instances[0]}
		if !platform {
			expected = append(expected, source.instances[4])
		}
		available, err := naming.SelectAllInstances(vo.SelectAllInstancesParam{})
		require.NoError(t, err)
		require.Equal(t, expected, available)
		delete(available[0].Metadata, "id")
		require.Equal(t, "original", source.instances[0].Metadata["id"])
		var notified []model.Instance
		require.NoError(t, naming.Subscribe(&vo.SubscribeParam{SubscribeCallback: func(instances []model.Instance, err error) {
			notified = instances
		}}))
		require.Equal(t, expected, notified)
	}
}

type transientNaming struct {
	namingSnapshot
	attempts, cleanups int
}

func (n *transientNaming) Subscribe(p *vo.SubscribeParam) error {
	n.attempts++
	if n.attempts == 1 {
		return fmt.Errorf("temporary naming error")
	}
	return n.namingSnapshot.Subscribe(p)
}

func (n *transientNaming) Unsubscribe(*vo.SubscribeParam) error {
	n.cleanups++
	return nil
}

func TestInterfaceSubscriptionRecoversWithoutDuplicateCallbacks(t *testing.T) {
	source := &transientNaming{}
	done := make(chan struct{})
	naming := &providerNamingClient{INamingClient: source, interfaceDone: done}
	notifications := 0
	param := &vo.SubscribeParam{SubscribeCallback: func([]model.Instance, error) { notifications++ }}
	require.NoError(t, naming.Subscribe(param))
	require.Equal(t, 2, source.attempts)
	require.Equal(t, 1, source.cleanups)
	require.Equal(t, 1, notifications)
	close(done)
	require.ErrorIs(t, naming.Subscribe(param), context.Canceled)
	require.Equal(t, 2, source.attempts)
	require.Equal(t, 1, notifications)
}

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

func startOtherProvider(t *testing.T) (*atomic.Int32, int) {
	t.Helper()
	var other atomic.Int32
	decoy := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		other.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	decoy.Config.Protocols = new(http.Protocols)
	decoy.Config.Protocols.SetUnencryptedHTTP2(true)
	decoy.Start()
	t.Cleanup(decoy.Close)
	return &other, decoy.Listener.Addr().(*net.TCPAddr).Port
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
	other, wrongPort := startOtherProvider(t)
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
			weight := 1.0
			if ns == scope.Namespace && group == scope.Group {
				selected = port
				// Selection must happen before the SDK rounds this weight to zero.
				weight = 0.1
			}
			for name, fields := range map[string]map[string]string{
				"providers:" + service + "::": {"interface": service, "protocol": constant.TriProtocol, "methods": "Call"},
				app:                           {constant.ExportedServicesRevisionPropertyName: revision, constant.MetadataStorageTypePropertyName: constant.RemoteMetadataStorageType, constant.ServiceInstanceEndpoints: "[]"},
			} {
				ok, err := naming.RegisterInstance(vo.RegisterInstanceParam{ServiceName: name, GroupName: group, Ip: "127.0.0.1", Port: uint64(selected), Weight: weight, Enable: true, Healthy: true, Ephemeral: true, Metadata: fields})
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
	query := url.Values{constant.NacosNamespaceID: {namespace}, constant.NacosGroupKey: {scope.Group}}
	if scope.Auth {
		query.Set(constant.NacosUsername, os.Getenv("NACOS_USERNAME"))
		query.Set(constant.NacosPassword, os.Getenv("NACOS_PASSWORD"))
	}
	direct := &discovery.Config{ID: service, Type: discovery.Nacos2, Address: discovery.AddressConfig{
		Registry: cfg.Address.Registry + "?" + query.Encode(),
	}}
	require.NoError(t, direct.PreProcess())
	lws, err := (&nacos2.Factory{}).NewListWatchers(direct)
	require.NoError(t, err)
	lw := lws[0].(*listerwatcher.NacosServiceListerWatcher)
	t.Cleanup(lw.Stop)
	t.Cleanup(lws[1].(interface{ Stop() }).Stop)
	lw.SetAvailabilityMetadataEnabled(true)
	require.Eventually(t, func() bool {
		list, err := lw.List(metav1.ListOptions{})
		if err != nil {
			return false
		}
		found := 0
		for _, resource := range list.(*meshresource.NacosServiceResourceList).Items {
			if resource.Name == app || resource.Name == "providers:"+service+"::" {
				if len(resource.Spec.Instances) != 1 || resource.Spec.Instances[0].Port != int64(port) ||
					(resource.Name == app && len(resource.Spec.Revisions) != 1) {
					return false
				}
				found++
			}
		}
		return found == 2
	}, 8*time.Second, 200*time.Millisecond)
	want := 0
	for _, registryConfig := range []*discovery.Config{cfg, direct} {
		for _, mode := range []string{constant.RegistryTypeInterface, constant.RegistryTypeService} {
			value, err := consumer.Call(context.Background(), registryConfig.ID, registryConfig, mode, op, []any{"hello"}, 6*time.Second)
			require.NoError(t, err, mode)
			require.Equal(t, "ok hello", value)
			want++
			require.EqualValues(t, want, target.attempts.Load(), mode)
			require.Zero(t, other.Load(), mode)
		}
	}
	// Same tenant, dataId and group, but a different, unavailable Config
	// center. The last successful lookup must not route another RPC.
	offline := *direct
	offline.Address.ConfigCenter = "nacos://127.0.0.1:1?" + query.Encode()
	_, err = consumer.Call(context.Background(), offline.ID, &offline, constant.RegistryTypeService, op, []any{"offline"}, 3*time.Second)
	require.ErrorContains(t, err, "not-executed")
	require.EqualValues(t, want, target.attempts.Load())
	require.Zero(t, other.Load())
}

func TestNacosConfigDoesNotFallBackToSharedSnapshots(t *testing.T) {
	for _, address := range []string{"nacos://127.0.0.1:8848", "nacos://127.0.0.1:8849?nacos.namespaceId=orders"} {
		params, err := nacosParameters(&discovery.Config{}, address)
		require.NoError(t, err)
		require.True(t, params.ClientConfig.DisableUseSnapShot)
	}
}
