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

// Package registry configures external registries for the controller and workload agent.
package registry

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"

	"github.com/nacos-group/nacos-sdk-go/v2/clients"
	"github.com/nacos-group/nacos-sdk-go/v2/clients/naming_client"
	"github.com/nacos-group/nacos-sdk-go/v2/common/constant"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"

	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

func OpenZooKeeper(address, cluster, namespace, secret string) (*workload.ZooKeeperRegistry, error) {
	user, password := os.Getenv("ZOOKEEPER_USERNAME"), os.Getenv("ZOOKEEPER_PASSWORD")
	if secret != "" && (user == "" || password == "") {
		return nil, fmt.Errorf("missing ZooKeeper registration credentials")
	}
	return workload.OpenZooKeeper(address, cluster, namespace, user, password)
}

func OpenNacos(address, namespace, group string) (naming_client.INamingClient, func(), error) {
	host, port, err := net.SplitHostPort(address)
	n, parseErr := strconv.ParseUint(port, 10, 16)
	if err != nil || host == "" || parseErr != nil || n == 0 || n > 64535 || group == "" {
		return nil, nil, fmt.Errorf("invalid Nacos configuration")
	}
	dir, err := os.MkdirTemp("", "dubbo-nacos-")
	if err != nil {
		return nil, nil, err
	}
	client, err := clients.NewNamingClient(vo.NacosClientParam{
		ServerConfigs: []constant.ServerConfig{{IpAddr: host, Port: n}},
		ClientConfig: &constant.ClientConfig{NamespaceId: namespace, TimeoutMs: 4000,
			Username: os.Getenv("NACOS_USERNAME"), Password: os.Getenv("NACOS_PASSWORD"),
			LogDir: filepath.Join(dir, "logs"), CacheDir: filepath.Join(dir, "cache"), LogLevel: "warn",
			NotLoadCacheAtStart: true, UpdateCacheWhenEmpty: true, DisableUseSnapShot: true},
	})
	if err != nil {
		os.RemoveAll(dir)
		return nil, nil, err
	}
	return client, func() {
		client.CloseClient()
		os.RemoveAll(dir)
	}, nil
}
