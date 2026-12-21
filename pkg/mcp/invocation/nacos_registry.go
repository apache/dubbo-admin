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
	"errors"

	"dubbo.apache.org/dubbo-go/v3/common"
	"dubbo.apache.org/dubbo-go/v3/common/constant"
	"dubbo.apache.org/dubbo-go/v3/common/extension"
	"dubbo.apache.org/dubbo-go/v3/registry"
	gxnacos "github.com/dubbogo/gost/database/kv/nacos"

	"github.com/apache/dubbo-admin/pkg/config/discovery"
	"github.com/apache/dubbo-admin/pkg/core/clients"
)

const nacosInterfaceProtocol = "dubbo-admin-mcp-nacos"

func init() {
	extension.SetRegistry(nacosInterfaceProtocol, newNacosInterfaceRegistry)
}

type nacosInterfaceRegistry struct {
	registry.Registry
}

func nacosClientName(scope string) string {
	return nacosInterfaceProtocol + "-" + scope
}

// The SDK logs registry URLs. Open the same shared clients its Nacos builders
// use without putting platform credentials in those URLs. Only the naming
// builder appends the namespace. Release our references after SDK initialization.
func preparePlatformNacos(cfg *discovery.Config, key referenceKey) (func(), error) {
	params, err := clients.PlatformNacosParameters(cfg)
	if err != nil {
		return nil, err
	}
	name := nacosClientName(key.registryScope())
	naming, err := gxnacos.NewNacosNamingClient(name+params.ClientConfig.NamespaceId, true, params.ServerConfigs, *params.ClientConfig)
	if err != nil {
		return nil, errors.New("cannot start platform Nacos naming client")
	}
	if key.mode != constant.RegistryTypeService {
		return naming.Close, nil
	}
	config, err := gxnacos.NewNacosConfigClient(name, true, params.ServerConfigs, *params.ClientConfig)
	if err != nil {
		naming.Close()
		return nil, errors.New("cannot start platform Nacos configuration client")
	}
	return func() {
		config.Close()
		naming.Close()
	}, nil
}

func newNacosInterfaceRegistry(url *common.URL) (registry.Registry, error) {
	native := url.Clone()
	native.Protocol = constant.NacosKey
	native.SetParam(constant.RegistryKey, constant.NacosKey)
	native.SetParam(constant.ClientNameKey, nacosClientName(url.GetParam(constant.RegistryNamespaceKey, "")))
	native.SetParam(constant.RegistryNamespaceKey, url.GetParam(nativeRegistryNamespace, ""))
	reg, err := extension.GetRegistry(constant.NacosKey, native)
	if err != nil {
		return nil, err
	}
	return &nacosInterfaceRegistry{reg}, nil
}

// The pinned SDK preloads the directory without seeding the Nacos listener's
// instance map. Let Subscribe deliver the initial snapshot so the first removal
// also reaches the directory. Remove this workaround after dubbo-go#3479.
func (*nacosInterfaceRegistry) LoadSubscribeInstances(*common.URL, registry.NotifyListener) error {
	return nil
}
