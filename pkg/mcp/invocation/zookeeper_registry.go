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
	"fmt"
	"path"
	"strings"
	"time"

	"dubbo.apache.org/dubbo-go/v3/common"
	"dubbo.apache.org/dubbo-go/v3/common/constant"
	"dubbo.apache.org/dubbo-go/v3/common/extension"
	"dubbo.apache.org/dubbo-go/v3/registry"
	"dubbo.apache.org/dubbo-go/v3/remoting"
	"dubbo.apache.org/dubbo-go/v3/remoting/zookeeper"
	"github.com/dubbogo/go-zookeeper/zk"
	gxset "github.com/dubbogo/gost/container/set"
	gxzk "github.com/dubbogo/gost/database/kv/zk"

	"github.com/apache/dubbo-admin/pkg/core/clients"
	"github.com/apache/dubbo-admin/pkg/core/logger"
)

const (
	zkDigestProtocol    = "dubbo-admin-mcp-zookeeper"
	zkInterfaceProtocol = "dubbo-admin-mcp-zookeeper-interface"
)

func init() {
	extension.SetRegistry(zkDigestProtocol, newDigestRegistry)
	extension.SetRegistry(zkInterfaceProtocol, newZooKeeperInterfaceRegistry)
}

func newDigestRegistry(url *common.URL) (registry.Registry, error) {
	credentials, err := clients.ZKDigestCredentials()
	if err != nil {
		return nil, err
	}
	// Both SDK builders use Location as the shared client name. Reserve a
	// separate pool entry so an anonymous reference to this same endpoint
	// cannot acquire the authenticated session.
	name := zkDigestProtocol + "-" + url.GetParam(constant.RegistryNamespaceKey, "")
	client, err := gxzk.NewZookeeperClient(name, strings.Split(url.Location, ","), true,
		gxzk.WithZkTimeOut(url.GetParamDuration(constant.RegistryTimeoutKey, constant.DefaultRegTimeout)))
	if err != nil {
		return nil, err
	}
	defer client.Close()
	if err := client.Conn.AddAuth("digest", credentials); err != nil {
		return nil, fmt.Errorf("ZooKeeper authentication failed: %w", err)
	}
	native := url.Clone()
	native.Location = name
	if native.GetParam(applicationNativeProtocol, "") == constant.ZookeeperKey {
		return newApplicationRegistry(native)
	}
	return newZooKeeperInterfaceRegistry(native)
}

func newZooKeeperInterfaceRegistry(url *common.URL) (registry.Registry, error) {
	native := url.Clone()
	native.Protocol = constant.ZookeeperKey
	native.SetParam(constant.RegistryKey, constant.ZookeeperKey)
	native.SetParam(constant.RegistryNamespaceKey, url.GetParam(nativeRegistryNamespace, ""))
	reg, err := extension.GetRegistry(constant.ZookeeperKey, native)
	if err != nil {
		return nil, err
	}
	return interfaceRegistry{reg}, nil
}

// The SDK's ZooKeeper metadata report opens a separate anonymous session.
// Watch the mapping on the discovery session, including creation after startup.
func (s *applicationSubscription) watchZKMapping() {
	conn := s.registry.zk.Conn
	key := path.Join(s.registry.zkRoot, mappingGroup, s.service)
	for {
		data, _, watcher, err := conn.GetW(key)
		if errors.Is(err, zk.ErrNoNode) {
			var exists bool
			exists, _, watcher, err = conn.ExistsW(key)
			if err == nil && exists {
				conn.RemoveWatcher(watcher)
				continue
			}
		}
		if err != nil {
			logger.Sugar().Debugw("MCP ZooKeeper mapping unavailable", "service", s.service, "error", err)
			select {
			case <-s.done:
				return
			case <-time.After(time.Second):
				continue
			}
		}
		apps := gxset.NewSet()
		for _, app := range strings.Split(string(data), ",") {
			apps.Add(strings.TrimSpace(app))
		}
		if err := s.updateApps(apps, false); err != nil {
			logger.Sugar().Debugw("MCP application metadata unavailable", "service", s.service, "error", err)
		}
		select {
		case <-s.done:
			conn.RemoveWatcher(watcher)
			return
		case <-watcher.EvtCh:
		}
	}
}

type zkInstanceChange func()

func (refresh zkInstanceChange) DataChange(remoting.Event) bool {
	refresh()
	return true
}

func zkInstanceWatch(client *gxzk.ZookeeperClient, group string) instanceWatch {
	return func(app string, refresh func()) (func(), error) {
		listener := zookeeper.NewZkEventListener(client)
		// The SDK takes its provider-filter branch when any part of the
		// path contains "providers", even an application name. A non-nil
		// empty URL matches plain instance IDs without a service filter.
		listener.ListenServiceEvent(common.NewURLWithOptions(), path.Join("/", group, app), zkInstanceChange(refresh))
		return listener.Close, nil
	}
}
