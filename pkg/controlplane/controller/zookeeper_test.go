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

package controller

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/dubbogo/go-zookeeper/zk"
	jsonpatch "gopkg.in/evanphx/json-patch.v4"
	apps "k8s.io/api/apps/v1"
	core "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/wait"

	"github.com/apache/dubbo-admin/pkg/controlplane/istio"
	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

func testZooKeeper(t *testing.T, cluster string) *workload.ZooKeeperRegistry {
	t.Helper()
	if os.Getenv("DUBBO_DISPOSABLE_ZOOKEEPER") != "1" {
		t.Skip("use release/platform/test-zookeeper.sh")
	}
	registry, err := workload.OpenZooKeeper("127.0.0.1:2181", cluster, "apps", "xds-test", "disposable")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(registry.Close)
	err = wait.PollUntilContextTimeout(context.Background(), 100*time.Millisecond, 20*time.Second, true, func(ctx context.Context) (bool, error) {
		_, err := registry.Members("inventory", 50051)
		return err == nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return registry
}

// Exercise distinct writer/reader sessions and actual session expiry on close.
func TestManagedZooKeeperIntegration(t *testing.T) {
	p := newPlatform()
	ctx := context.Background()
	reader := testZooKeeper(t, p.Cluster)
	p.ZooKeeper = reader
	pod := examplePod("provider-1", "inventory", "10.4.2.1", "v1", istio.SourceZooKeeper)
	if _, err := p.Kube.CoreV1().Pods(p.Namespace).Create(ctx, pod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	d := workload.Declaration{Application: "inventory", Port: 50051, Providers: []workload.Contract{inventory}, Ready: true, Started: true}
	if _, err := p.Exchange(ctx, pod, d); err != nil {
		t.Fatal(err)
	}
	check := func(count int) {
		t.Helper()
		if err := p.ReconcileAll(ctx); err != nil {
			t.Fatal(err)
		}
		obj, err := p.Dynamic.Resource(resourceFor("ServiceEntry")).Namespace("apps").Get(ctx, "dubbo-inventory", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		eps, _, _ := unstructured.NestedSlice(obj.Object, "spec", "endpoints")
		if len(eps) != count || obj.GetOwnerReferences()[0].Name != "inbound-inventory" {
			t.Fatal(eps)
		}
		view, err := p.View(ctx, "inventory")
		if err != nil || view.Binding.Source.ZooKeeper == nil || view.RegistryUnavailable() || len(view.Instances) != 1 || view.Instances[0].Nacos || view.Instances[0].ZooKeeper != (count == 1) {
			t.Fatal("unexpected ZooKeeper view", err)
		}
	}
	check(0)
	writer, err := workload.OpenZooKeeper("127.0.0.1:2181", p.Cluster, p.Namespace, "xds-test", "disposable")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if writer != nil {
			writer.Close()
		}
	}()
	agent := workload.ZooKeeperRegistration{Registry: writer, UID: string(pod.UID), IP: pod.Status.PodIP}
	err = wait.PollUntilContextTimeout(ctx, 50*time.Millisecond, 5*time.Second, true, func(context.Context) (bool, error) { return agent.Publish(d) == nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	if err = agent.Publish(d); err != nil {
		t.Fatal(err)
	}
	check(1)
	if other, err := testZooKeeper(t, "other-site").Members(d.Application, 50051); err != nil || len(other) != 0 {
		t.Fatal("cross-cluster leak", err)
	}
	if other, err := reader.Members(d.Application, 50052); err != nil || len(other) != 0 {
		t.Fatal("wrong port", err)
	}
	foreign := workload.ZooKeeperRegistration{Registry: testZooKeeper(t, p.Cluster), UID: agent.UID, IP: agent.IP}
	if foreign.Publish(d) == nil {
		t.Fatal("adopted a foreign session")
	}
	if err := foreign.Withdraw(); err != nil {
		t.Fatal(err)
	}
	check(1)
	anonymous, _, err := zk.Connect([]string{"127.0.0.1:2181"}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer anonymous.Close()
	if _, _, err = anonymous.Get(reader.Root() + "/inventory/" + agent.UID); err != zk.ErrNoAuth {
		t.Fatal("managed ACL", err)
	}
	// A management action can remove a leaf during a live session. Rebuild
	// it on the next heartbeat, but never accept a persistent replacement.
	if err := anonymous.AddAuth("digest", []byte("xds-test:disposable")); err != nil {
		t.Fatal(err)
	}
	path := reader.Root() + "/inventory/" + agent.UID
	data, stat, err := anonymous.Get(path)
	if err != nil || stat.EphemeralOwner == 0 {
		t.Fatal("expected ephemeral registration", err)
	}
	if err = anonymous.Delete(path, stat.Version); err != nil {
		t.Fatal(err)
	}
	if _, err = anonymous.Create(path, data, 0, zk.AuthACL(zk.PermAll)); err != nil {
		t.Fatal(err)
	}
	check(0)
	if agent.Publish(d) == nil {
		t.Fatal("adopted persistent replacement")
	}
	if err = anonymous.Delete(path, 0); err != nil {
		t.Fatal(err)
	}
	if err = agent.Publish(d); err != nil {
		t.Fatal(err)
	}
	check(1)
	if err := agent.Withdraw(); err != nil {
		t.Fatal(err)
	}
	check(0)
	if err := agent.Publish(d); err != nil {
		t.Fatal(err)
	}
	check(1)
	writer.Close()
	writer = nil
	err = wait.PollUntilContextTimeout(ctx, 50*time.Millisecond, 15*time.Second, true, func(context.Context) (bool, error) {
		members, err := reader.Members("inventory", 50051)
		return err == nil && len(members) == 0, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	check(0)
	if err := foreign.Publish(d); err != nil {
		t.Fatal(err)
	}
	check(1)
}

type testZooKeeperSnapshot struct {
	members map[string]string
	down    bool
}

func (*testZooKeeperSnapshot) Root() string { return "/dubbo-xds/c1/apps" }
func (s *testZooKeeperSnapshot) Members(_ string, _ uint32) (map[string]string, error) {
	if s.down {
		return nil, errors.New("unavailable")
	}
	return s.members, nil
}

func TestZooKeeperInjection(t *testing.T) {
	for _, source := range []string{istio.SourceZooKeeper, istio.SourceDualZooKeeper} {
		t.Run(source, func(t *testing.T) {
			inject := Injector{Namespace: "apps", Cluster: "c1", Endpoint: "https://control", Image: "agent", Source: istio.SourceZooKeeper, NacosAddress: "nacos:8848", NacosSecret: "nacos"}
			dep := &apps.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "inventory", Namespace: "apps"}}
			dep.Spec.Template.Spec.Containers = []core.Container{{Name: "sdk", Image: "app"}}
			if source == istio.SourceDualZooKeeper {
				dep.Spec.Template.Labels = map[string]string{workload.Source: source}
			}
			if _, err := inject.mutate(dep.DeepCopy()); err == nil {
				t.Fatal("accepted unavailable source")
			}
			inject.ZooKeeperAddress = "registry:2181"
			inject.ZooKeeperSecret = "xds-registration"
			raw, _ := json.Marshal(dep)
			changes, err := inject.mutate(dep)
			if err != nil {
				t.Fatal(err)
			}
			data, _ := json.Marshal(changes)
			patch, err := jsonpatch.DecodePatch(data)
			if err != nil {
				t.Fatal(err)
			}
			out, err := patch.Apply(raw)
			if err != nil {
				t.Fatal(err)
			}
			if err = json.Unmarshal(out, dep); err != nil {
				t.Fatal(err)
			}
			tmpl := dep.Spec.Template
			agent := tmpl.Spec.Containers[1]
			if tmpl.Labels[workload.Source] != source || !slices.Contains(agent.Args, "-zookeeper") || slices.Contains(agent.Args, "-nacos") || slices.Contains(agent.Args, "-dual") != istio.IsDual(source) {
				t.Fatal(agent.Args)
			}
			for _, e := range tmpl.Spec.Containers[0].Env {
				if e.Name == "ZOOKEEPER_PASSWORD" {
					t.Fatal("app received registry credentials")
				}
			}
			if len(agent.Env) != 4 || agent.Env[3].ValueFrom.SecretKeyRef.Name != "xds-registration" {
				t.Fatal(agent.Env)
			}
			if again, err := inject.mutate(dep); err != nil || len(again) > 0 {
				t.Fatal("not idempotent", err)
			}
			dep.Spec.Template.Labels[workload.Source] = istio.SourceNacos
			if _, err := inject.mutate(dep); err == nil {
				t.Fatal("ignored injected registry mismatch")
			}
		})
	}
}
