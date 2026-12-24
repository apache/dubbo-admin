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
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/dubbogo/go-zookeeper/zk"

	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	"github.com/apache/dubbo-admin/pkg/core/logger"
)

type ZKLogger struct{}

func (z *ZKLogger) Printf(s string, i ...interface{}) {
	logger.Debugf(s, i...)
}

// NewZKConnection creates a new zookeeper connection
// address format: zookeeper://host:port
func NewZKConnection(address string) (*zk.Conn, error) {
	zkUrl, err := url.Parse(address)
	if err != nil {
		return nil, bizerror.Wrap(err, bizerror.ZKError,
			fmt.Sprintf("cannot parse url for zookeeper, url: %s", address))
	}
	conn, _, err := zk.Connect([]string{zkUrl.Host}, time.Second*1, func(c *zk.Conn) {
		c.SetLogger(&ZKLogger{})
	})
	if err != nil {
		logger.Errorf("cannot connect to zookeeper, url: %s", address)
		return nil, bizerror.Wrap(err, bizerror.ZKError,
			fmt.Sprintf("cannot connect to zookeeper, url: %s", address))
	}
	return conn, nil
}

// NewZKEndpointConnection authenticates to the selected registry or config center without embedding credentials in URLs.
func NewZKEndpointConnection(address string, auth bool) (*zk.Conn, error) {
	if !auth {
		return NewZKConnection(address)
	}
	credentials, err := ZKDigestCredentials()
	if err != nil {
		return nil, err
	}
	conn, err := NewZKConnection(address)
	if err != nil {
		return nil, err
	}
	if err = conn.AddAuth("digest", credentials); err != nil {
		conn.Close()
		return nil, fmt.Errorf("ZooKeeper authentication failed: %w", err)
	}
	return conn, nil
}

// ZKDigestCredentials reads the identity shared by discovery and MCP.
func ZKDigestCredentials() ([]byte, error) {
	user, password := os.Getenv("ZOOKEEPER_USERNAME"), os.Getenv("ZOOKEEPER_PASSWORD")
	if user == "" || password == "" || strings.Contains(user, ":") {
		return nil, fmt.Errorf("invalid ZooKeeper digest credentials")
	}
	return []byte(user + ":" + password), nil
}

// ZKRuleACL grants only named SDK identities read access to newly created
// rules. Use ZooKeeper digest ACL IDs so Admin never needs the SDK passwords.
func ZKRuleACL(auth bool) ([]zk.ACL, error) {
	if !auth {
		return zk.WorldACL(zk.PermAll), nil
	}
	acl := zk.AuthACL(zk.PermAll)
	ids := strings.TrimSpace(os.Getenv("ZOOKEEPER_READER_DIGESTS"))
	if ids == "" {
		return acl, nil
	}
	for _, s := range strings.Split(ids, ",") {
		id := strings.TrimSpace(s)
		name, digest, ok := strings.Cut(id, ":")
		data, err := base64.StdEncoding.Strict().DecodeString(digest)
		if !ok || name == "" || strings.ContainsAny(id, " \t\n\r") || err != nil || len(data) != 20 {
			return nil, fmt.Errorf("ZOOKEEPER_READER_DIGESTS requires comma-separated ZooKeeper digest ACL IDs")
		}
		acl = append(acl, zk.ACL{Scheme: "digest", ID: id, Perms: zk.PermRead})
	}
	return acl, nil
}
