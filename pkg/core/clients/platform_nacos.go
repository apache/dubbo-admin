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
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	nacos "github.com/nacos-group/nacos-sdk-go/v2/clients"
	"github.com/nacos-group/nacos-sdk-go/v2/clients/config_client"
	"github.com/nacos-group/nacos-sdk-go/v2/clients/naming_client"
	"github.com/nacos-group/nacos-sdk-go/v2/common/constant"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"

	"github.com/apache/dubbo-admin/pkg/config/discovery"
)

// PlatformNacosParameters resolves the platform endpoint and credentials for
// discovery and invocation without adding secrets to URLs or identifiers.
func PlatformNacosParameters(cfg *discovery.Config) (vo.NacosClientParam, error) {
	var p vo.NacosClientParam
	opt := cfg.Properties.PlatformNacos
	endpoint, err := url.Parse(cfg.Address.Registry)
	if opt == nil || strings.TrimSpace(opt.Group) == "" || err != nil || endpoint.Scheme != "nacos" || endpoint.Hostname() == "" || endpoint.RawQuery != "" || endpoint.User != nil || endpoint.Fragment != "" || endpoint.Path != "" {
		return p, fmt.Errorf("invalid platform Nacos endpoint")
	}
	port, err := strconv.ParseUint(endpoint.Port(), 10, 16)
	if err != nil || port == 0 || port > 64535 {
		return p, fmt.Errorf("invalid Nacos server port")
	}
	client := &constant.ClientConfig{NamespaceId: opt.Namespace, TimeoutMs: 4000, LogLevel: "warn", NotLoadCacheAtStart: true, DisableUseSnapShot: true, UpdateCacheWhenEmpty: true}
	if opt.Auth {
		client.Username, client.Password = os.Getenv("NACOS_USERNAME"), os.Getenv("NACOS_PASSWORD")
		if client.Username == "" || client.Password == "" {
			return p, fmt.Errorf("Nacos credentials unavailable")
		}
	}
	p.ServerConfigs = []constant.ServerConfig{{IpAddr: endpoint.Hostname(), Port: port}}
	p.ClientConfig = client
	return p, nil
}

func PlatformNacosClients(cfg *discovery.Config) (config_client.IConfigClient, naming_client.INamingClient, error) {
	p, err := PlatformNacosParameters(cfg)
	if err != nil {
		return nil, nil, err
	}
	dir, err := os.MkdirTemp("", "dubbo-admin-nacos-")
	if err != nil {
		return nil, nil, err
	}
	p.ClientConfig.LogDir = filepath.Join(dir, "logs")
	p.ClientConfig.CacheDir = filepath.Join(dir, "cache")
	config, err := nacos.NewConfigClient(p)
	if err != nil {
		return nil, nil, fmt.Errorf("cannot start platform Nacos configuration client")
	}
	naming, err := nacos.NewNamingClient(p)
	if err != nil {
		config.CloseClient()
		return nil, nil, fmt.Errorf("cannot start platform Nacos naming client")
	}
	return config, naming, nil
}
