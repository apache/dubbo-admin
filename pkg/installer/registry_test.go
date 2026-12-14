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

package installer

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/dubbogo/go-zookeeper/zk"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"

	"github.com/apache/dubbo-admin/pkg/config/discovery"
	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
	"github.com/apache/dubbo-admin/pkg/core/clients"
)

// Only use a new, disposable registry bound to loopback. This test writes a
// traditional rule and a managed registration and must never target user data.
func TestPackagedConsoleWithNacos(t *testing.T) {
	if os.Getenv("DUBBO_DISPOSABLE_NACOS") != "1" || os.Getenv("DUBBO_ADMIN_BINARY") == "" {
		t.Skip("use release/platform/test-nacos.sh")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	const address = "127.0.0.1:8848"
	client := http.Client{Timeout: time.Second, Transport: &http.Transport{}}
	for {
		res, err := client.Get("http://" + address + "/nacos/v1/console/health/readiness")
		if err == nil {
			res.Body.Close()
			if res.StatusCode == 200 {
				break
			}
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Second):
		}
	}
	testConsole(t, address)
}

func checkRegistry(t *testing.T, ctx context.Context, opts Options, c *http.Client, origin string) {
	t.Helper()
	cfg := &discovery.Config{Address: discovery.AddressConfig{Registry: "nacos://" + opts.Nacos.Address}, Properties: discovery.Properties{PlatformNacos: &discovery.PlatformNacos{Group: opts.Nacos.TraditionalGroup}}}
	config, naming, err := clients.PlatformNacosClients(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer config.CloseClient()
	defer naming.CloseClient()
	reg := workload.Registration{Client: naming, Group: opts.Nacos.Group, IP: "10.0.1.3", UID: "test-uid"}
	decl := workload.Declaration{Application: "inventory", Ready: true, Port: 50051}
	if err = reg.Publish(decl); err != nil {
		t.Fatal(err)
	}
	verify := func(group string, want int) {
		t.Helper()
		for {
			members, err := naming.SelectAllInstances(vo.SelectAllInstancesParam{GroupName: group, ServiceName: decl.Application})
			if err == nil && len(members) == want && (want == 0 || members[0].Metadata["dubbo.apache.org/pod-uid"] == reg.UID) {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatalf("group %s has %d members, want %d", group, len(members), want)
			case <-time.After(250 * time.Millisecond):
			}
		}
	}
	verify(opts.Nacos.Group, 1)
	verify(opts.Nacos.TraditionalGroup, 0)
	if err = reg.Withdraw(); err != nil {
		t.Fatal(err)
	}
	verify(opts.Nacos.Group, 0)
	checkRegistryRule(t, ctx, c, origin, opts.Cluster+"-traditional", func(verb string) {
		rule, err := config.GetConfig(vo.ConfigParam{DataId: "inventory.configurators", Group: "dubbo"})
		if verb == http.MethodDelete {
			if rule != "" {
				t.Fatal("governor delete not reflected by Nacos")
			}
		} else if err != nil || !strings.Contains(rule, "1800") {
			t.Fatal("governor timeout not found in Nacos", err)
		}
	})
}

func TestPackagedConsoleWithZooKeeper(t *testing.T) {
	if os.Getenv("DUBBO_DISPOSABLE_ZOOKEEPER") != "1" || os.Getenv("DUBBO_ADMIN_BINARY") == "" {
		t.Skip("use release/platform/test-zookeeper.sh")
	}
	t.Run("standalone", func(t *testing.T) {
		t.Setenv("ZOOKEEPER_USERNAME", "")
		testConsole(t, "zookeeper")
	})
	t.Run("digest", func(t *testing.T) {
		t.Setenv("ZOOKEEPER_USERNAME", "test-admin")
		t.Setenv("ZOOKEEPER_PASSWORD", "admin-test-only")
		t.Setenv("ZOOKEEPER_READER_DIGESTS", zk.DigestACL(zk.PermRead, "test-app", "app-test-only")[0].ID)
		testConsole(t, "zookeeper")
	})
}

func checkZookeeper(t *testing.T, ctx context.Context, opts Options, c *http.Client, origin string) {
	t.Helper()
	conn, err := clients.NewZKConnection("zookeeper://" + opts.Zookeeper.Address)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, p := range []string{"/services", "/dubbo/metadata", "/dubbo/config", "/dubbo/mapping"} {
		if ok, _, err := conn.Exists(p); err != nil || !ok {
			t.Fatalf("%s not initialized: %v", p, err)
		}
	}
	const path = "/dubbo/config/dubbo/inventory.configurators"
	if opts.Zookeeper.Secret != "" {
		if err = conn.AddAuth("digest", []byte("test-app:app-test-only")); err != nil {
			t.Fatal(err)
		}
		anonymous, err := clients.NewZKConnection("zookeeper://" + opts.Zookeeper.Address)
		if err != nil {
			t.Fatal(err)
		}
		defer anonymous.Close()
		checkRegistryRule(t, ctx, c, origin, opts.Cluster+"-zookeeper", func(verb string) {
			if verb == http.MethodDelete {
				return
			}
			if _, _, err := anonymous.Get(path); err != zk.ErrNoAuth {
				t.Fatalf("uncredentialed reader: %v", err)
			}
			if data, _, err := conn.Get(path); err != nil || !strings.Contains(string(data), "1800") {
				t.Fatalf("SDK reader: %v", err)
			}
			if _, err := conn.Set(path, []byte("unexpected"), -1); err != zk.ErrNoAuth {
				t.Fatalf("SDK writer: %v", err)
			}
		})
		return
	}
	checkRegistryRule(t, ctx, c, origin, opts.Cluster+"-zookeeper", func(verb string) {
		data, _, err := conn.Get(path)
		if verb == http.MethodDelete {
			if err != zk.ErrNoNode {
				t.Fatalf("expected deleted ZooKeeper node, got %v", err)
			}
		} else if err != nil || !strings.Contains(string(data), "1800") {
			t.Fatalf("missing ZooKeeper config after %s: %v", verb, err)
		}
	})
}

func checkRegistryRule(t *testing.T, ctx context.Context, c *http.Client, origin, mesh string, check func(string)) {
	t.Helper()
	path := origin + "/api/v1/configurator/inventory.configurators?mesh=" + mesh
	body := `{"configVersion":"v3.0","scope":"application","key":"inventory","enabled":true,"configs":[{"side":"consumer","enabled":true,"parameters":{"timeout":"1800"}}]}`
	for _, verb := range []string{http.MethodPost, http.MethodGet, http.MethodDelete} {
		req, err := http.NewRequestWithContext(ctx, verb, path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		response, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		response.Body.Close()
		var result struct{ Code string }
		if err != nil || response.StatusCode != 200 || json.Unmarshal(data, &result) != nil || result.Code != "Success" {
			t.Fatalf("governor %s HTTP %d: %.240s", verb, response.StatusCode, data)
		}
		check(verb)
	}
}
