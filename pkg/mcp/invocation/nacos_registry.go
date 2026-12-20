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
	"dubbo.apache.org/dubbo-go/v3/common"
	"dubbo.apache.org/dubbo-go/v3/common/constant"
	"dubbo.apache.org/dubbo-go/v3/common/extension"
	"dubbo.apache.org/dubbo-go/v3/registry"
)

const nacosInterfaceProtocol = "dubbo-admin-mcp-nacos"

func init() {
	extension.SetRegistry(nacosInterfaceProtocol, newNacosInterfaceRegistry)
}

type nacosInterfaceRegistry struct {
	registry.Registry
}

func newNacosInterfaceRegistry(url *common.URL) (registry.Registry, error) {
	native := url.Clone()
	native.Protocol = constant.NacosKey
	native.SetParam(constant.RegistryKey, constant.NacosKey)
	native.SetParam(constant.ClientNameKey, nacosInterfaceProtocol+"-"+url.GetParam(constant.RegistryNamespaceKey, ""))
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
