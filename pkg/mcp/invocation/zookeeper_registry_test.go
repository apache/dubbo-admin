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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"dubbo.apache.org/dubbo-go/v3/common/constant"
	"dubbo.apache.org/dubbo-go/v3/metadata/info"
	"dubbo.apache.org/dubbo-go/v3/protocol/invocation"
	"github.com/dubbogo/go-zookeeper/zk"
	"github.com/stretchr/testify/require"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/config/discovery"
	"github.com/apache/dubbo-admin/pkg/core/clients"
)

func TestZooKeeperDigestInvocation(t *testing.T) {
	addr := os.Getenv("DUBBO_ADMIN_E2E_ZK_ADDR")
	if addr == "" {
		t.Skip("set DUBBO_ADMIN_E2E_ZK_ADDR to a disposable ZooKeeper server")
	}
	t.Setenv("ZOOKEEPER_USERNAME", "mcp-test")
	t.Setenv("ZOOKEEPER_PASSWORD", fmt.Sprint(time.Now().UnixNano()))
	cfg := &discovery.Config{ID: "zk", Type: discovery.Zookeeper, Address: discovery.AddressConfig{
		Registry: "zookeeper://" + strings.TrimPrefix(addr, "zookeeper://") + "?group=orders&metadata-report.group=orders",
	}, Properties: discovery.Properties{ZookeeperAuth: true}}
	conn, err := clients.NewZKEndpointConnection(cfg.Address.Registry, true)
	require.NoError(t, err)
	t.Cleanup(conn.Close)
	create := func(key string, data []byte, private bool) {
		t.Helper()
		acl := zk.WorldACL(zk.PermAll)
		if private {
			acl = zk.AuthACL(zk.PermAll)
		}
		_, err := conn.Create(key, data, 0, acl)
		if !private && err == zk.ErrNodeExists {
			return
		}
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Delete(key, -1) })
	}
	for _, root := range []string{"/dubbo", "/dubbo/mapping", "/dubbo/metadata", "/services"} {
		create(root, nil, false)
	}
	service := fmt.Sprintf("demo.Digest%d", time.Now().UnixNano())
	app, rev := "providers-"+service, "r1"
	target, port := startAttemptProvider(t, service, constant.TriProtocol)
	address := fmt.Sprintf("tri://127.0.0.1:%d/%s?interface=%s&methods=Call&side=provider", port, service, service)
	create("/dubbo/"+service, nil, true)
	create("/dubbo/"+service+"/providers", nil, true)
	create("/dubbo/"+service+"/providers/"+url.QueryEscape(address), nil, true)
	create("/dubbo/mapping/"+service, []byte(app), true)
	create("/services/"+app, nil, true)
	instance, err := json.Marshal(map[string]any{
		"name": app, "id": "one", "address": "127.0.0.1", "port": port, "serviceType": "DYNAMIC",
		"payload": map[string]any{"metadata": map[string]string{
			constant.ExportedServicesRevisionPropertyName: rev, constant.MetadataStorageTypePropertyName: constant.RemoteMetadataStorageType, constant.ServiceInstanceEndpoints: "[]",
		}},
	})
	require.NoError(t, err)
	create("/services/"+app+"/one", instance, true)
	metadata, err := json.Marshal(info.NewMetadataInfoWithParams(app, rev, map[string]*info.ServiceInfo{
		service + ":tri": {Name: service, Protocol: constant.TriProtocol, Params: map[string]string{"interface": service, "methods": "Call"}},
	}))
	require.NoError(t, err)
	create("/dubbo/metadata/"+app, nil, true)
	create("/dubbo/metadata/"+app+"/"+rev, metadata, true)

	// Both roots advertise the same signature. Discovery only validates
	// /dubbo and /services, regardless of the registry URL's group.
	other, wrongPort := startOtherProvider(t)
	create("/orders", nil, false)
	create("/orders/"+service, nil, true)
	create("/orders/"+service+"/providers", nil, true)
	wrongAddress := strings.Replace(address, fmt.Sprintf(":%d/", port), fmt.Sprintf(":%d/", wrongPort), 1)
	create("/orders/"+service+"/providers/"+url.QueryEscape(wrongAddress), nil, true)
	create("/orders/mapping", nil, false)
	create("/orders/mapping/"+service, []byte(app), true)
	create("/orders/metadata", nil, false)
	create("/orders/metadata/"+app, nil, true)
	create("/orders/metadata/"+app+"/"+rev, metadata, true)
	create("/orders/"+app, nil, true)
	create("/orders/"+app+"/one", bytes.Replace(instance, []byte(fmt.Sprintf(`"port":%d`, port)), []byte(fmt.Sprintf(`"port":%d`, wrongPort)), 1), true)

	client := NewClient()
	t.Cleanup(func() {
		for _, ref := range client.refs {
			ref.options.GetInvoker().Destroy()
		}
	})
	op := &meshproto.MCPOperation{ServiceName: service, MethodName: "Call", Protocol: constant.TriProtocol, ParameterTypes: []string{"java.lang.String"}}
	for i, mode := range []string{constant.RegistryTypeInterface, constant.RegistryTypeService} {
		value, err := client.Call(context.Background(), cfg.ID, cfg, mode, op, []any{"hello"}, 4*time.Second)
		require.NoError(t, err, mode)
		require.Equal(t, "ok hello", value)
		anonymous := *cfg
		anonymous.Properties.ZookeeperAuth = false
		_, err = client.Call(context.Background(), cfg.ID, &anonymous, mode, op, []any{"hello"}, time.Second)
		require.ErrorContains(t, err, "not-executed", mode)
		require.EqualValues(t, i+1, target.attempts.Load(), mode)
		require.Zero(t, other.Load(), mode)
	}

	// The app name contains "providers". The SDK must still watch instance
	// data changes without treating this node as an interface registration.
	inactive, err := json.Marshal(info.NewMetadataInfoWithParams(app, "r2", map[string]*info.ServiceInfo{}))
	require.NoError(t, err)
	create("/dubbo/metadata/"+app+"/r2", inactive, true)
	var dir *safeInvoker
	for key, ref := range client.refs {
		if key.mode == constant.RegistryTypeService && key.zkAuth {
			dir = ref.options.GetInvoker().(*safeInvoker)
		}
	}
	require.NotNil(t, dir)
	waitForSize := func(data []byte, count int) {
		t.Helper()
		_, err := conn.Set("/services/"+app+"/one", data, -1)
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			return len(dir.list(invocation.NewRPCInvocation("Call", nil, nil))) == count
		}, 5*time.Second, 50*time.Millisecond)
	}
	waitForSize(bytes.Replace(instance, []byte(`"r1"`), []byte(`"r2"`), 1), 0)
	_, err = client.Call(context.Background(), cfg.ID, cfg, constant.RegistryTypeService, op, []any{"hello"}, time.Second)
	require.ErrorContains(t, err, "not-executed")
	require.EqualValues(t, 2, target.attempts.Load())
	waitForSize(instance, 1)
	_, err = client.Call(context.Background(), cfg.ID, cfg, constant.RegistryTypeService, op, []any{"hello"}, time.Second)
	require.NoError(t, err)
	require.EqualValues(t, 3, target.attempts.Load())
}
