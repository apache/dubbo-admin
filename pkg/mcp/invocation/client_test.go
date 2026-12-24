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
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	hessian "github.com/apache/dubbo-go-hessian2"
	javaexception "github.com/apache/dubbo-go-hessian2/java_exception"
	"github.com/stretchr/testify/require"

	"dubbo.apache.org/dubbo-go/v3/common/constant"
	"dubbo.apache.org/dubbo-go/v3/common/extension"
	"dubbo.apache.org/dubbo-go/v3/registry"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	discovery "github.com/apache/dubbo-admin/pkg/config/discovery"
	logcfg "github.com/apache/dubbo-admin/pkg/config/log"
	"github.com/apache/dubbo-admin/pkg/core/logger"
)

func TestMain(m *testing.M) {
	// Match Admin startup before concurrent SDK subscriptions can log.
	dir, err := os.MkdirTemp("", "dubbo-admin-invocation-test-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	cfg := logcfg.DefaultLogConfig()
	cfg.OutputPath = filepath.Join(dir, "dubbo-admin.log")
	logger.Init(cfg)
	m.Run()
}

func TestRegistryReferenceUsesSafeCluster(t *testing.T) {
	extension.SetRegistry(zkInterfaceProtocol, registry.NewMockRegistry)
	extension.SetRegistry(applicationRegistryProtocol, registry.NewMockRegistry)
	t.Cleanup(func() {
		extension.SetRegistry(zkInterfaceProtocol, newZooKeeperInterfaceRegistry)
		extension.SetRegistry(applicationRegistryProtocol, newApplicationRegistry)
	})
	for _, mode := range []string{constant.RegistryTypeInterface, constant.RegistryTypeService} {
		for _, wire := range []string{constant.DubboProtocol, constant.TriProtocol} {
			t.Run(mode+"/"+wire, func(t *testing.T) {
				config := &discovery.Config{
					ID:   "mcp-test-" + mode + "-" + wire,
					Type: discovery.Zookeeper,
					Address: discovery.AddressConfig{
						Registry: "zookeeper://127.0.0.1:8848",
					},
				}
				consumer := &Client{}
				operation := &meshproto.MCPOperation{
					ServiceName: "org.apache.dubbo.mcp.TestService" + mode + wire,
					MethodName:  "update",
					Protocol:    wire,
				}
				_, err := consumer.Call(context.Background(), "test-mesh", config,
					mode, operation, nil, time.Second)
				var callErr *CallError
				if !errors.As(err, &callErr) || callErr.Outcome != NotExecuted {
					t.Fatalf("no-provider call returned %v, want not-executed", err)
				}
				consumer.mu.Lock()
				if len(consumer.refs) != 1 {
					t.Fatalf("created %d references, want one", len(consumer.refs))
				}
				probe := NewClient()
				service := &hessianService{}
				for key, ref := range consumer.refs {
					probe.refs[key] = &reference{service: service, options: ref.options}
					require.IsType(t, (*safeInvoker)(nil), ref.options.GetInvoker())
				}
				consumer.mu.Unlock()
				for _, want := range []Outcome{NotExecuted, UnknownOutcome} {
					service.invoke = func(ctx context.Context, _ string, _ []string, _ []hessian.Object) (any, error) {
						if want == UnknownOutcome {
							ctx.Value(dispatchStateKey{}).(*atomic.Uint32).Store(dispatchStarted)
						}
						panic("SDK extension failed")
					}
					_, err := probe.Call(context.Background(), "test-mesh", config, mode, operation, nil, time.Second)
					require.ErrorAs(t, err, &callErr)
					require.Equal(t, want, callErr.Outcome)
				}
			})
		}
	}
}

func TestCachedReferenceAndCanceledWaiterBypassBlockedInitialization(t *testing.T) {
	// Model an SDK initializer that already holds the process-wide permit.
	referenceInitPermit <- struct{}{}
	defer func() { <-referenceInitPermit }()

	hot := referenceKey{mesh: "warm", service: "example.HotService"}
	cached := &reference{}
	consumer := &Client{refs: map[referenceKey]*reference{hot: cached}}
	hotCtx, cancelHot := context.WithTimeout(context.Background(), time.Second)
	defer cancelHot()
	ref, err := consumer.getReference(hotCtx, hot, nil)
	if err != nil || ref != cached {
		t.Fatalf("cached reference = %p, %v; want %p while initialization is blocked", ref, err, cached)
	}

	cold := referenceKey{mesh: "cold", service: "example.ColdService"}
	coldCtx, cancelCold := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancelCold()
	done := make(chan error, 1)
	go func() {
		_, err := consumer.getReference(coldCtx, cold, nil)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("blocked reference wait returned %v, want deadline exceeded", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("blocked reference waiter ignored its deadline")
	}
	if ref := consumer.cachedReference(cold); ref != nil {
		t.Fatalf("canceled waiter created a reference: %p", ref)
	}
}

func TestRegistryOptionsPreserveAddressConfiguration(t *testing.T) {
	registryURL, err := url.Parse("nacos://admin:secret@127.0.0.1:8848?" +
		"namespace=public&group=APP&timeout=7s&ttl=2m&simplified=true&" +
		"preferred=true&zone=zone-a&weight=11&accesskey=ak&secretkey=sk&" +
		"custom=value")
	if err != nil {
		t.Fatal(err)
	}
	key := referenceKey{mesh: "mesh-a", mode: constant.RegistryTypeService, protocol: constant.TriProtocol}
	opts, err := registryOptions(registryURL, key)
	if err != nil {
		t.Fatal(err)
	}
	config := registry.NewOptions(opts...).Registry
	if config.Address != applicationRegistryProtocol+"://127.0.0.1:8848" ||
		config.Username != "" || config.Password != "" ||
		config.Namespace == "" || config.Namespace == "public" || config.Group != "APP" ||
		config.Timeout != "7s" || config.TTL != "2m0s" ||
		!config.Simplified || !config.Preferred ||
		config.Zone != "zone-a" || config.Weight != 11 ||
		config.RegistryType != constant.RegistryTypeInterface ||
		config.Params[applicationNativeProtocol] != constant.NacosKey ||
		config.Params[nativeRegistryNamespace] != "public" ||
		config.Params[constant.RegistryAccessKey] != "" ||
		config.Params[constant.RegistrySecretKey] != "" ||
		config.Params["custom"] != "value" {
		t.Fatalf("registry configuration lost: %+v", config)
	}
	params, err := nacosParameters(&discovery.Config{}, registryURL.String())
	require.NoError(t, err)
	require.Equal(t, "admin", params.ClientConfig.Username)
	require.Equal(t, "secret", params.ClientConfig.Password)
	require.Equal(t, "ak", params.ClientConfig.AccessKey)
	require.Equal(t, "sk", params.ClientConfig.SecretKey)
	key.mesh = "mesh-b"
	other, err := registryOptions(registryURL, key)
	if err != nil {
		t.Fatal(err)
	}
	if registry.NewOptions(other...).Registry.Namespace == config.Namespace {
		t.Fatal("application references in two meshes share an SDK registry cache key")
	}
}

func TestNacosInterfaceSubscriptionScope(t *testing.T) {
	addr, err := url.Parse("nacos://127.0.0.1:8848?namespace=retail&group=staging")
	require.NoError(t, err)
	scope := func(mesh, service, protocol string) string {
		opts, err := registryOptions(addr, referenceKey{
			mesh: mesh, service: service, protocol: protocol, mode: constant.RegistryTypeInterface,
		})
		require.NoError(t, err)
		config := registry.NewOptions(opts...).Registry
		require.Equal(t, nacosInterfaceProtocol+"://127.0.0.1:8848", config.Address)
		require.Equal(t, "retail", config.Params[nativeRegistryNamespace])
		require.Equal(t, "staging", config.Group)
		return config.Namespace
	}
	first := scope("a", "Order", "dubbo")
	require.Equal(t, first, scope("a", "Member", "dubbo"))
	require.NotEqual(t, first, scope("a", "Order", "tri"))
	require.NotEqual(t, first, scope("b", "Order", "dubbo"))
}

func TestNacosReferenceAcceptsSpacedRegistryEndpoints(t *testing.T) {
	address := "nacos://a:8848, b:8849?group=MULTI&namespace=orders%2C%20retail"
	cfg := &discovery.Config{Type: discovery.Nacos2, Address: discovery.AddressConfig{Registry: address + "&timeout=bad"}}
	// Fail before opening the SDK client, after parsing the registry address and scope.
	_, err := newReference(referenceKey{mode: constant.RegistryTypeInterface}, cfg)
	require.ErrorContains(t, err, "invalid registry timeout")
	params, err := nacosParameters(cfg, address)
	require.NoError(t, err)
	require.Len(t, params.ServerConfigs, 2)
	require.Equal(t, "b", params.ServerConfigs[1].IpAddr)
	require.EqualValues(t, 8849, params.ServerConfigs[1].Port)
	require.Equal(t, "orders, retail", params.ClientConfig.NamespaceId)
}

func TestNativeNacosParametersTakePrecedenceInBothModes(t *testing.T) {
	addr, err := url.Parse("nacos://127.0.0.1:8848?nacos.namespaceId=retail&namespace=public&nacos.group=orders&group=other&nacos.username=test&nacos.password=a%2Bb%26c")
	require.NoError(t, err)
	params, err := nacosParameters(&discovery.Config{}, addr.String())
	require.NoError(t, err)
	require.Equal(t, "retail", params.ClientConfig.NamespaceId)
	require.Equal(t, "test", params.ClientConfig.Username)
	require.Equal(t, "a+b&c", params.ClientConfig.Password)
	for _, mode := range []string{constant.RegistryTypeInterface, constant.RegistryTypeService} {
		opts, err := registryOptions(addr, referenceKey{mode: mode})
		require.NoError(t, err)
		cfg := registry.NewOptions(opts...).Registry
		require.Equal(t, params.ClientConfig.NamespaceId, cfg.Params[nativeRegistryNamespace])
		require.Equal(t, "orders", cfg.Group)
		require.NotContains(t, cfg.Params, constant.NacosPassword)
	}
	addr.RawQuery = "nacos.namespaceId=%xx"
	_, err = registryOptions(addr, referenceKey{})
	require.Error(t, err)
}

func TestZooKeeperReferencesUseDiscoveryRoots(t *testing.T) {
	addr, err := url.Parse("zookeeper://127.0.0.1:2181?group=orders&registry.group=other&metadata-report.group=archive")
	require.NoError(t, err)
	for _, mode := range []string{constant.RegistryTypeInterface, constant.RegistryTypeService} {
		opts, err := registryOptions(addr, referenceKey{mode: mode, group: "business"})
		require.NoError(t, err)
		config := registry.NewOptions(opts...).Registry
		require.Empty(t, config.Group)
		for _, key := range []string{"group", constant.RegistryGroupKey, constant.MetadataReportGroupKey} {
			require.NotContains(t, config.Params, key)
		}
	}
}

func TestZooKeeperInterfaceCacheSeparatesWireProtocols(t *testing.T) {
	registryURL, err := url.Parse("zookeeper://admin:secret@127.0.0.1:2181?group=services&namespace=existing")
	if err != nil {
		t.Fatal(err)
	}
	var previous string
	for _, protocol := range []string{constant.DubboProtocol, constant.TriProtocol} {
		key := referenceKey{mesh: "mesh-a", mode: constant.RegistryTypeInterface, protocol: protocol}
		opts, err := registryOptions(registryURL, key)
		if err != nil {
			t.Fatal(err)
		}
		config := registry.NewOptions(opts...).Registry
		if config.Address != zkInterfaceProtocol+"://127.0.0.1:2181" || config.Group != "" ||
			config.Username != "admin" || config.Password != "secret" ||
			config.Params[nativeRegistryNamespace] != "existing" || config.Namespace == "" || config.Namespace == previous {
			t.Fatalf("unexpected %s registry options: %+v", protocol, config)
		}
		previous = config.Namespace
	}
}

func TestReadLocalMetadataRejectsInvalidServiceURL(t *testing.T) {
	cases := []struct {
		name   string
		params string
		want   string
	}{
		{name: "missing parameters", want: "decode local metadata service parameters"},
		{name: "malformed parameters", params: `{"protocol":`, want: "decode local metadata service parameters"},
		{name: "missing protocol", params: `{"port":"20880"}`, want: "invalid local metadata service protocol"},
		{name: "unsupported protocol", params: `{"protocol":"registry","port":"20880"}`, want: "invalid local metadata service protocol"},
		{name: "missing port", params: `{"protocol":"dubbo"}`, want: "invalid local metadata service port"},
		{name: "zero port", params: `{"protocol":"tri","port":"0"}`, want: "invalid local metadata service port"},
		{name: "port out of range", params: `{"protocol":"tri","port":"65536"}`, want: "invalid local metadata service port"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			instance := &registry.DefaultServiceInstance{
				ServiceName: "mcp-test",
				Metadata: map[string]string{
					constant.ExportedServicesRevisionPropertyName: "revision-1",
					constant.MetadataStorageTypePropertyName:      constant.DefaultMetadataStorageType,
					constant.MetadataServiceURLParamsPropertyName: tc.params,
				},
			}
			metadata, err := (&applicationRegistry{}).readMetadata(instance)
			if metadata != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("readMetadata() = %v, %v, want no metadata and an error containing %q", metadata, err, tc.want)
			}
		})
	}
}

func TestInvalidInvocationNeverCreatesReference(t *testing.T) {
	client := NewClient()
	_, err := client.Call(context.Background(), "test-mesh",
		&discovery.Config{ID: "test", Type: discovery.Zookeeper},
		constant.RegistryTypeInterface,
		&meshproto.MCPOperation{ServiceName: "Test", MethodName: "update", Protocol: constant.TriProtocol},
		nil, 0)
	var callErr *CallError
	if !errors.As(err, &callErr) || callErr.Outcome != NotExecuted || len(client.refs) != 0 {
		t.Fatalf("invalid invocation returned %v and %d references", err, len(client.refs))
	}
}

func TestWireParameterTypesPreservePublishedSignature(t *testing.T) {
	const list = "java.util.List<java.lang.Long>"
	const nested = "java.util.Map<java.lang.String,java.util.List<com.example.Order>>[]"
	published := []string{list, nested, "long", "java.lang.String[]"}
	require.Equal(t, []string{"java.util.List", "java.util.Map[]", "long", "java.lang.String[]"}, wireParameterTypes(published))
	require.Equal(t, []string{list, nested, "long", "java.lang.String[]"}, published)
}

func TestProviderResultRecognizesOnlyTypedJavaExceptions(t *testing.T) {
	business := javaexception.NewDubboGenericException("java.lang.IllegalStateException", "rejected")
	business.Cause = business
	for _, v := range []any{business, &hessian.UnknownException{DetailMessage: "rejected"}} {
		result, err := providerResult(constant.TriProtocol, v)
		require.Nil(t, result)
		var remote *CallError
		require.ErrorAs(t, err, &remote)
		require.Equal(t, RemoteError, remote.Outcome)
		require.Equal(t, constant.TriProtocol, remote.Protocol)
		require.ErrorContains(t, err, "rejected")
		require.NotContains(t, err.Error(), "StackTrace")
	}
	for _, v := range []any{nil, "java exception: normal string", map[string]any{"exception": "ok"}} {
		result, err := providerResult(constant.TriProtocol, v)
		require.NoError(t, err)
		require.Equal(t, v, result)
	}
}
