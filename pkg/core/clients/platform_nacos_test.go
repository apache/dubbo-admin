/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements. See the NOTICE file distributed with
 * this work for additional information regarding copyright ownership.
 * The ASF licenses this file to You under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with
 * the License. You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package clients

import (
	"github.com/apache/dubbo-admin/pkg/config/discovery"
	"testing"
)

func TestPlatformNacosParameters(t *testing.T) {
	cfg := &discovery.Config{Type: discovery.Nacos2, Address: discovery.AddressConfig{Registry: "nacos://registry.apps.svc:8848"}, Properties: discovery.Properties{PlatformNacos: &discovery.PlatformNacos{Group: "orders", Namespace: "blue", Auth: true}}}
	t.Setenv("NACOS_USERNAME", "operator")
	t.Setenv("NACOS_PASSWORD", "")
	if _, err := PlatformNacosParameters(cfg); err == nil {
		t.Fatal("accepted missing credentials")
	}
	t.Setenv("NACOS_PASSWORD", "test value")
	p, err := PlatformNacosParameters(cfg)
	if err != nil || p.ClientConfig.Username != "operator" || p.ClientConfig.Password != "test value" || p.ClientConfig.NamespaceId != "blue" || p.ServerConfigs[0].Port != 8848 {
		t.Fatal("invalid client settings", err)
	}
	cfg.Address.Registry += "?password=hidden"
	if _, err = PlatformNacosParameters(cfg); err == nil {
		t.Fatal("accepted credentials in URL")
	}
}
