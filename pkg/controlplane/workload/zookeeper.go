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

package workload

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dubbogo/go-zookeeper/zk"
	"k8s.io/apimachinery/pkg/util/validation"
)

// Resolve the single Service address on each dial. The library's default
// provider resolves it once, synchronously, which makes a DNS outage at
// startup take down the webhook even for unrelated Kubernetes services.
type serviceAddress struct {
	address string
	tried   bool
}

func (s *serviceAddress) Init(servers []string) error {
	if len(servers) != 1 {
		return fmt.Errorf("expected one ZooKeeper service address")
	}
	s.address = servers[0]
	return nil
}
func (*serviceAddress) Len() int { return 1 }
func (s *serviceAddress) Next() (string, bool) {
	retry := s.tried
	s.tried = true
	return s.address, retry
}
func (*serviceAddress) Connected() {}

// ZooKeeperRegistry uses a separate tree from traditional Dubbo registration.
// One agent owns one session. A controller only reads immutable leaf records.
type ZooKeeperRegistry struct {
	conn          *zk.Conn
	root          string
	acl           []zk.ACL
	authenticated atomic.Bool
}

func OpenZooKeeper(address, cluster, namespace, user, password string) (*ZooKeeperRegistry, error) {
	host, port, err := net.SplitHostPort(address)
	n, parseErr := strconv.ParseUint(port, 10, 16)
	if err != nil || parseErr != nil || n == 0 || len(validation.IsDNS1123Subdomain(host)) != 0 ||
		len(validation.IsDNS1123Label(cluster)) != 0 || len(validation.IsDNS1123Label(namespace)) != 0 ||
		strings.Contains(user, ":") || (user == "") != (password == "") {
		return nil, fmt.Errorf("invalid managed ZooKeeper endpoint, credentials or scope")
	}
	conn, events, err := zk.Connect([]string{address}, 12*time.Second, zk.WithLogInfo(false), zk.WithHostProvider(&serviceAddress{}))
	if err != nil {
		return nil, err
	}
	r := &ZooKeeperRegistry{conn: conn, root: "/dubbo-xds/" + cluster + "/" + namespace, acl: zk.WorldACL(zk.PermAll)}
	if user == "" {
		r.authenticated.Store(true)
	} else {
		r.acl = zk.AuthACL(zk.PermAll)
		// A registry outage must not prevent the webhook or other sources
		// from starting. The ZooKeeper client replays auth on reconnect.
		go func() {
			for event := range events {
				if event.State != zk.StateHasSession {
					continue
				}
				if err := conn.AddAuth("digest", []byte(user+":"+password)); err == nil {
					r.authenticated.Store(true)
					return
				} else if err == zk.ErrAuthFailed || err == zk.ErrClosing {
					return
				}
			}
		}()
	}
	return r, nil
}

func (r *ZooKeeperRegistry) Root() string { return r.root }
func (r *ZooKeeperRegistry) Close()       { r.conn.Close() }
func (r *ZooKeeperRegistry) session() int64 {
	if !r.authenticated.Load() || r.conn.State() != zk.StateHasSession {
		return 0
	}
	return r.conn.SessionID()
}

type zooKeeperInstance struct {
	UID      string `json:"uid"`
	IP       string `json:"ip"`
	Port     uint32 `json:"port"`
	Protocol string `json:"protocol"`
	TLSMode  string `json:"tlsMode"`
}

func (m zooKeeperInstance) valid() bool {
	ip, err := netip.ParseAddr(m.IP)
	return len(validation.IsDNS1123Label(m.UID)) == 0 && err == nil && ip.IsGlobalUnicast() && ip.Zone() == "" && m.Port > 0 && m.Port <= 65535 && m.Protocol == "tri" && m.TLSMode == "istio"
}

// Members distinguishes a confirmed absence from a partial or failed read.
// Recheck the parent after reading the immutable ephemeral children so a
// concurrent re-registration cannot be mistaken for a complete snapshot.
func (r *ZooKeeperRegistry) Members(application string, port uint32) (map[string]string, error) {
	session := r.session()
	if session == 0 || len(validation.IsDNS1123Subdomain(application)) != 0 {
		return nil, fmt.Errorf("ZooKeeper session or application unavailable")
	}
	path := r.root + "/" + application
	children, before, err := r.conn.Children(path)
	members := make(map[string]string, len(children))
	if err == zk.ErrNoNode && session == r.session() {
		return members, nil
	}
	if err != nil {
		return nil, err
	}
	for _, uid := range children {
		if len(validation.IsDNS1123Label(uid)) != 0 {
			continue
		}
		data, stat, err := r.conn.Get(path + "/" + uid)
		if err != nil {
			return nil, err
		}
		var ep zooKeeperInstance
		if stat.EphemeralOwner == 0 || stat.Version != 0 || len(data) > 1024 || json.Unmarshal(data, &ep) != nil ||
			!ep.valid() || ep.UID != uid || ep.Port != port {
			continue
		}
		members[uid] = ep.IP
	}
	ok, after, err := r.conn.Exists(path)
	if err != nil || !ok || session != r.session() || before.Czxid != after.Czxid || before.Pzxid != after.Pzxid {
		return nil, fmt.Errorf("ZooKeeper membership changed during read")
	}
	return members, nil
}

// ZooKeeperRegistration is used only by the serialized Sync and withdrawal
// callbacks of a single Pod. Recheck ownership on every SDK heartbeat.
type ZooKeeperRegistration struct {
	Registry *ZooKeeperRegistry
	IP, UID  string
	current  string
	data     []byte
}

func (a *ZooKeeperRegistration) Publish(d Declaration) error {
	r := a.Registry
	instance := zooKeeperInstance{UID: a.UID, IP: a.IP, Port: uint32(d.Port), Protocol: "tri", TLSMode: "istio"}
	if r == nil || !instance.valid() || len(validation.IsDNS1123Subdomain(d.Application)) != 0 || !d.Ready || d.Stopping {
		return fmt.Errorf("invalid ZooKeeper registration")
	}
	session := r.session()
	if session == 0 {
		return fmt.Errorf("ZooKeeper registration session unavailable")
	}
	parent := r.root + "/" + d.Application
	path := parent + "/" + a.UID
	data, err := json.Marshal(instance)
	if err != nil {
		return err
	}
	if a.current != "" && (a.current != path || !bytes.Equal(a.data, data)) {
		if err := a.Withdraw(); err != nil {
			return err
		}
	}
	if a.current == path {
		ok, stat, err := r.conn.Exists(path)
		if err != nil {
			return err
		}
		if ok && stat.EphemeralOwner == session && stat.Version == 0 && session == r.session() {
			return nil
		}
	}
	prefix := ""
	for _, component := range strings.Split(parent[1:], "/") {
		prefix += "/" + component
		exists, _, err := r.conn.Exists(prefix)
		if err != nil {
			return err
		}
		if !exists {
			if _, err = r.conn.Create(prefix, nil, 0, r.acl); err != nil && err != zk.ErrNodeExists {
				return err
			}
		}
	}
	// Track the intent before sending Create. A lost response must not
	// prevent withdrawal if the write succeeded on the server.
	a.current, a.data = path, data
	_, err = r.conn.Create(path, data, zk.FlagEphemeral, r.acl)
	if err == zk.ErrNodeExists {
		// Never adopt a different session's registration after a restart.
		old, stat, readErr := r.conn.Get(path)
		if readErr != nil || stat.EphemeralOwner != session || stat.Version != 0 || !bytes.Equal(old, data) {
			return fmt.Errorf("conflicting ZooKeeper registration")
		}
		err = nil
	}
	if err == nil && session != r.session() {
		return fmt.Errorf("ZooKeeper session changed during registration")
	}
	return err
}

func (a *ZooKeeperRegistration) Withdraw() error {
	if a.current == "" {
		return nil
	}
	r := a.Registry
	session := r.session()
	if session == 0 {
		return fmt.Errorf("ZooKeeper withdrawal session unavailable")
	}
	ok, stat, err := r.conn.Exists(a.current)
	if err != nil {
		return err
	}
	if ok && stat.EphemeralOwner == session && session == r.session() {
		if err = r.conn.Delete(a.current, stat.Version); err != nil && err != zk.ErrNoNode {
			return err
		}
	}
	a.current = ""
	a.data = nil
	return nil
}
