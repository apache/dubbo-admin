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
	"maps"
	"sync"
	"time"

	"dubbo.apache.org/dubbo-go/v3/common"
	"dubbo.apache.org/dubbo-go/v3/common/constant"
	"dubbo.apache.org/dubbo-go/v3/common/extension"
	"dubbo.apache.org/dubbo-go/v3/registry"
	"dubbo.apache.org/dubbo-go/v3/remoting/nacos"
	gxnacos "github.com/dubbogo/gost/database/kv/nacos"
	"github.com/nacos-group/nacos-sdk-go/v2/clients/naming_client"
	"github.com/nacos-group/nacos-sdk-go/v2/model"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"

	"github.com/apache/dubbo-admin/pkg/config/discovery"
	"github.com/apache/dubbo-admin/pkg/core/clients"
)

const nacosInterfaceProtocol = "dubbo-admin-mcp-nacos"
const platformNacosKey = "mcp.registry.platform"

func init() {
	extension.SetRegistry(nacosInterfaceProtocol, newNacosInterfaceRegistry)
}

type nacosInterfaceRegistry struct {
	registry.Registry
	done chan struct{}
	stop sync.Once
}

func (r *nacosInterfaceRegistry) Destroy() {
	r.stop.Do(func() {
		close(r.done)
		r.Registry.Destroy()
	})
}

// The SDK subscribes on its own goroutine. Retry only discovery setup,
// never a business invocation. Application listeners own their retries.
func retrySubscription(done <-chan struct{}, subscribe func() error) error {
	for delay := time.Second; ; delay = min(2*delay, 30*time.Second) {
		select {
		case <-done:
			return context.Canceled
		default:
		}
		err := subscribe()
		if err == nil || done == nil {
			return err
		}
		select {
		case <-done:
			return context.Canceled
		case <-time.After(delay):
		}
	}
}

func nacosClientName(scope string) string {
	return nacosInterfaceProtocol + "-" + scope
}

func nacosParameters(cfg *discovery.Config, address string) (vo.NacosClientParam, error) {
	if cfg.Properties.PlatformNacos != nil {
		return clients.PlatformNacosParameters(cfg)
	}
	u, err := clients.NacosURL(address)
	if err != nil {
		return vo.NacosClientParam{}, err
	}
	servers, client, err := nacos.GetNacosConfig(u)
	// SDK disk snapshots are keyed by data ID, group and tenant only.
	// A failed read must not use mappings or revisions from another center.
	client.DisableUseSnapShot = true
	return vo.NacosClientParam{ServerConfigs: servers, ClientConfig: &client}, err
}

// The SDK logs registry URLs. Open the same shared clients its Nacos builders
// use without putting credentials in those URLs. Only the naming
// builder appends the namespace. Release our references after SDK initialization.
func prepareNacos(cfg *discovery.Config, key referenceKey) (func(), error) {
	params, err := nacosParameters(cfg, cfg.Address.Registry)
	if err != nil {
		return nil, err
	}
	name := nacosClientName(key.registryScope())
	naming, err := gxnacos.NewNacosNamingClient(name+params.ClientConfig.NamespaceId, true, params.ServerConfigs, *params.ClientConfig)
	if err != nil {
		return nil, errors.New("cannot start Nacos naming client")
	}
	if key.mode != constant.RegistryTypeService {
		return naming.Close, nil
	}
	if key.configCenter != "" {
		params, err = nacosParameters(cfg, key.configCenter)
		if err != nil {
			naming.Close()
			return nil, err
		}
	}
	config, err := gxnacos.NewNacosConfigClient(name, true, params.ServerConfigs, *params.ClientConfig)
	if err != nil {
		naming.Close()
		return nil, errors.New("cannot start Nacos configuration client")
	}
	return func() {
		config.Close()
		naming.Close()
	}, nil
}

// Filter before dubbo-go rounds weights, rewrites health on notifications
// and removes instance IDs from the SDK's shared metadata maps.
type providerNamingClient struct {
	naming_client.INamingClient
	platform      bool
	interfaceDone <-chan struct{}
}

func (c *providerNamingClient) providers(instances []model.Instance) []model.Instance {
	out := make([]model.Instance, 0, len(instances))
	for _, ins := range instances {
		if !ins.Enable || !ins.Healthy || ins.Weight <= 0 || (c.platform && ins.Metadata["dubbo.apache.org/pod-uid"] != "") {
			continue
		}
		ins.Metadata = maps.Clone(ins.Metadata)
		out = append(out, ins)
	}
	return out
}

func (c *providerNamingClient) SelectAllInstances(param vo.SelectAllInstancesParam) ([]model.Instance, error) {
	instances, err := c.INamingClient.SelectAllInstances(param)
	return c.providers(instances), err
}

func (c *providerNamingClient) Subscribe(param *vo.SubscribeParam) error {
	callback := param.SubscribeCallback
	param.SubscribeCallback = func(instances []model.Instance, err error) {
		callback(c.providers(instances), err)
	}
	// The pinned interface listener discards Subscribe errors. Handle them
	// before returning to it, removing the SDK callback between attempts.
	return retrySubscription(c.interfaceDone, func() error {
		if err := c.INamingClient.Subscribe(param); err != nil {
			return errors.Join(err, c.INamingClient.Unsubscribe(param))
		}
		return nil
	})
}

// The SDK builders share a naming client by name and namespace. Install the
// filter once on our own scoped client before handing it to either builder.
func prepareProviderNaming(native *common.URL, interfaceDone <-chan struct{}) (*gxnacos.NacosNamingClient, error) {
	native.SetParam(constant.NacosNamespaceID, native.GetParam(constant.RegistryNamespaceKey, ""))
	native.SetParam(constant.NacosUsername, native.Username)
	native.SetParam(constant.NacosPassword, native.Password)
	native.SetParam(constant.NacosAccessKey, native.GetParam(constant.RegistryAccessKey, ""))
	native.SetParam(constant.NacosSecretKey, native.GetParam(constant.RegistrySecretKey, ""))
	native.SetParam(constant.NacosTimeout, native.GetParam(constant.RegistryTimeoutKey, constant.DefaultRegTimeout))
	naming, err := nacos.NewNacosClientByURL(native)
	if err != nil {
		return nil, err
	}
	if _, ok := naming.Client().(*providerNamingClient); !ok {
		naming.SetClient(&providerNamingClient{INamingClient: naming.Client(), platform: native.GetParamBool(platformNacosKey, false), interfaceDone: interfaceDone})
	}
	return naming, nil
}

func newNacosInterfaceRegistry(url *common.URL) (registry.Registry, error) {
	native := url.Clone()
	native.Protocol = constant.NacosKey
	native.SetParam(constant.RegistryKey, constant.NacosKey)
	native.SetParam(constant.ClientNameKey, nacosClientName(url.GetParam(constant.RegistryNamespaceKey, "")))
	native.SetParam(constant.RegistryNamespaceKey, url.GetParam(nativeRegistryNamespace, ""))
	done := make(chan struct{})
	naming, err := prepareProviderNaming(native, done)
	if err != nil {
		return nil, err
	}
	defer naming.Close()
	reg, err := extension.GetRegistry(constant.NacosKey, native)
	if err != nil {
		return nil, err
	}
	return &nacosInterfaceRegistry{Registry: interfaceRegistry{reg}, done: done}, nil
}

// The pinned SDK preloads the directory without seeding the Nacos listener's
// instance map. Let Subscribe deliver the initial snapshot so the first removal
// also reaches the directory. Remove this workaround after dubbo-go#3479.
func (*nacosInterfaceRegistry) LoadSubscribeInstances(*common.URL, registry.NotifyListener) error {
	return nil
}

func nacosInstanceWatch(client naming_client.INamingClient, group string) instanceWatch {
	return func(app string, refresh func()) (func(), error) {
		// Nacos updates its cache before this callback. Read the current SDK
		// snapshot and unsubscribe with the exact same callback address.
		var mu sync.Mutex
		param := &vo.SubscribeParam{GroupName: group, ServiceName: app}
		param.SubscribeCallback = func(_ []model.Instance, err error) {
			mu.Lock()
			defer mu.Unlock()
			if refresh != nil && err == nil {
				refresh()
			}
		}
		if err := client.Subscribe(param); err != nil {
			return nil, err
		}
		return func() {
			// Drain in-flight callbacks before the shared client is released.
			mu.Lock()
			refresh = nil
			mu.Unlock()
			_ = client.Unsubscribe(param)
		}, nil
	}
}
