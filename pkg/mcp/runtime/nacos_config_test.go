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

package runtime

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/nacos-group/nacos-sdk-go/v2/clients/config_client"
	"github.com/nacos-group/nacos-sdk-go/v2/model"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/tools/cache"

	"github.com/apache/dubbo-admin/pkg/common/constants"
	corediscovery "github.com/apache/dubbo-admin/pkg/core/discovery"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/discovery/nacos2/listerwatcher"
)

type providerConfigs struct {
	config_client.IConfigClient
	removed atomic.Bool
	invalid atomic.Bool
}

func (c *providerConfigs) SearchConfig(vo.SearchConfigParam) (*model.ConfigPage, error) {
	if c.removed.Load() {
		return &model.ConfigPage{}, nil
	}
	if c.invalid.Load() {
		return &model.ConfigPage{TotalCount: 1, PageItems: []model.ConfigItem{{DataId: "com.example.OrderService:::provider:orders-app", Group: constants.NacosConfigGroup, Content: `{}`}}}, nil
	}
	return &model.ConfigPage{TotalCount: 1, PageItems: []model.ConfigItem{{
		DataId: "com.example.OrderService:::provider:orders-app", Group: constants.NacosConfigGroup,
		Content: `{"canonicalName":"com.example.OrderService","parameters":{"application":"orders-app"},"methods":[{"name":"echo","parameterTypes":["java.lang.String"],"returnType":"void"}]}`,
	}}}, nil
}
func (*providerConfigs) ListenConfig(vo.ConfigParam) error       { return nil }
func (*providerConfigs) CancelListenConfig(vo.ConfigParam) error { return nil }
func (*providerConfigs) CloseClient()                            {}

func TestNacosConfigRemovalInvalidatesCachedTool(t *testing.T) {
	ctx, key, _ := newRuntimeFixture(t, corediscovery.SyncState{InitialSyncComplete: true, Healthy: true}, true)
	providers := ctx.stores[meshresource.ServiceProviderMetadataKind]
	require.NoError(t, providers.Delete(providers.List()[0]))
	cfg := ctx.config.Discovery[0]
	cfg.Properties.ConfigWatchPeriod = 1
	client := &providerConfigs{}
	lw, err := listerwatcher.NewConfigListerWatcher(meshresource.ServiceProviderMetadataKind, cfg, client, meshresource.ToServiceProviderMetadataResource, true, constants.ServiceProviderNacosKey, constants.NacosConfigGroup)
	require.NoError(t, err)
	reflector := cache.NewReflector(lw, &meshresource.ServiceProviderMetadataResource{}, providers, 0)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { defer close(done); reflector.Run(stop) }()
	defer func() { close(stop); <-done }()
	require.Eventually(t, func() bool { return len(providers.List()) == 1 }, 3*time.Second, 10*time.Millisecond)

	iv := &captureInvoker{}
	engine := gin.New()
	RegisterRoutes(engine, NewHandler(ctx, ctx.config.MCP, Options{Invoker: iv}))
	require.Equal(t, []string{"echo"}, listedToolNames(t, engine, key))
	require.NotContains(t, postMCP(t, engine, key, callEcho).Body.String(), "not-executed")
	require.Equal(t, 1, iv.count())

	client.invalid.Store(true)
	require.Eventually(t, func() bool { return len(providers.List()) == 0 }, 4*time.Second, 10*time.Millisecond)
	ctx.syncState.Healthy = false
	require.Contains(t, postMCP(t, engine, key, callEcho).Body.String(), "not-executed")
	require.Equal(t, 1, iv.count())

	client.invalid.Store(false)
	require.Eventually(t, func() bool { return len(providers.List()) == 1 }, 4*time.Second, 10*time.Millisecond)
	ctx.syncState.Healthy = true
	require.NotContains(t, postMCP(t, engine, key, callEcho).Body.String(), "not-executed")
	require.Equal(t, 2, iv.count())

	client.removed.Store(true)
	require.Eventually(t, func() bool { return len(providers.List()) == 0 }, 4*time.Second, 10*time.Millisecond)
	require.Len(t, ctx.stores[meshresource.RPCInstanceKind].List(), 1)
	require.Empty(t, listedToolNames(t, engine, key))
	require.Contains(t, postMCP(t, engine, key, callEcho).Body.String(), "not-executed")
	require.Equal(t, 2, iv.count())
}
