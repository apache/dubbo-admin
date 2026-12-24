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

package clients

import (
	"cmp"
	"fmt"
	"net/url"
	"strings"

	"dubbo.apache.org/dubbo-go/v3/common"
	"dubbo.apache.org/dubbo-go/v3/common/constant"
	dubbogonacos "dubbo.apache.org/dubbo-go/v3/remoting/nacos"
	nacosconfigclient "github.com/nacos-group/nacos-sdk-go/v2/clients/config_client"
	nacosnamingclient "github.com/nacos-group/nacos-sdk-go/v2/clients/naming_client"

	"github.com/apache/dubbo-admin/pkg/common/bizerror"
)

// ParseRegistryURL accepts the same comma-separated Nacos servers as the
// SDK. Trim only the server list so credentials and query values stay intact.
func ParseRegistryURL(address string) (*url.URL, error) {
	const prefix = constant.NacosKey + "://"
	if raw, ok := strings.CutPrefix(address, prefix); ok {
		end := strings.IndexAny(raw, "/?#")
		if end < 0 {
			end = len(raw)
		}
		start := strings.LastIndexByte(raw[:end], '@') + 1
		servers := strings.Split(raw[start:end], ",")
		for i := range servers {
			servers[i] = strings.TrimSpace(servers[i])
		}
		address = prefix + raw[:start] + strings.Join(servers, ",") + raw[end:]
	}
	return url.Parse(address)
}

// NacosURL resolves native Nacos keys before their registry/short aliases.
// Parse the query once so an escaped credential is not decoded twice by
// dubbo-go and a malformed namespace cannot silently select the default.
func NacosURL(address string) (*common.URL, error) {
	endpoint, err := ParseRegistryURL(address)
	if err != nil {
		return nil, fmt.Errorf("invalid Nacos address")
	}
	q, err := url.ParseQuery(endpoint.RawQuery)
	if err != nil {
		return nil, fmt.Errorf("invalid Nacos query parameters")
	}
	password, _ := endpoint.User.Password()
	alias := func(key string, values ...string) {
		if value := cmp.Or(values...); q.Get(key) == "" && value != "" {
			q.Set(key, value)
		}
	}
	alias(constant.NacosNamespaceID, q.Get("namespace"), q.Get(constant.RegistryNamespaceKey))
	alias(constant.NacosGroupKey, q.Get("group"), q.Get(constant.RegistryGroupKey))
	alias(constant.NacosUsername, q.Get("username"), endpoint.User.Username())
	alias(constant.NacosPassword, q.Get("password"), password)
	alias(constant.NacosAccessKey, q.Get("accesskey"), q.Get(constant.RegistryAccessKey))
	alias(constant.NacosSecretKey, q.Get("secretkey"), q.Get(constant.RegistrySecretKey))
	alias(constant.NacosTimeout, q.Get("timeout"), q.Get(constant.RegistryTimeoutKey))
	endpoint.User, endpoint.RawQuery = nil, ""
	u, err := common.NewURL(endpoint.String())
	if err != nil {
		return nil, err
	}
	u.SetParams(q)
	return u, nil
}

// CreateNacosClients creates nacos clients by url
// format: nacos://host:port?username=${uname}&password=${pwd}
func CreateNacosClients(url string) (nacosconfigclient.IConfigClient, nacosnamingclient.INamingClient, error) {
	nacosUrl, err := common.NewURL(url)
	if err != nil {
		return nil, nil, err
	}
	nacosUrl.AddParam(constant.ClientNameKey, url)
	configClient, err := dubbogonacos.NewNacosConfigClientByUrl(nacosUrl)
	if err != nil {
		return nil, nil, bizerror.Wrap(err, bizerror.NacosError,
			fmt.Sprintf("cannot create nacos config client for %s", url))
	}
	namingClient, err := dubbogonacos.NewNacosClientByURL(nacosUrl)
	if err != nil {
		return nil, nil, bizerror.Wrap(err, bizerror.NacosError,
			fmt.Sprintf("cannot create nacos naming client for %s", url))
	}
	return configClient.Client(), namingClient.Client(), nil
}
