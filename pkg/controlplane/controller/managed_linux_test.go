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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dubbogo/go-zookeeper/zk"
	clusterpb "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	endpointpb "github.com/envoyproxy/go-control-plane/envoy/config/endpoint/v3"
	listenerpb "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	_ "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/router/v3"
	_ "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	_ "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/tls/v3"
	discoverypb "github.com/envoyproxy/go-control-plane/envoy/service/discovery/v3"
	"github.com/nacos-group/nacos-sdk-go/v2/clients"
	"github.com/nacos-group/nacos-sdk-go/v2/clients/naming_client"
	"github.com/nacos-group/nacos-sdk-go/v2/common/constant"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	jsonpatch "gopkg.in/evanphx/json-patch.v4"
	apps "k8s.io/api/apps/v1"
	core "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/wait"

	wire "github.com/apache/dubbo-admin/api/workload/v2"
	"github.com/apache/dubbo-admin/pkg/controlplane/istio"
	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

// Two JVMs, actual shaded Netty UDS clients, actual workload agents and
// mapping storage. Only Kubernetes, projected identities and ADS are fixtures.
func TestLinuxManagedApplications(t *testing.T) {
	for _, mode := range []string{"consumer-first", "provider-first", "mutual"} {
		t.Run(mode, func(t *testing.T) { runManaged(t, mode) })
	}
}

func disposableNacosConfig(dir string) *constant.ClientConfig {
	cfg := &constant.ClientConfig{TimeoutMs: 4000, LogDir: filepath.Join(dir, "logs"), CacheDir: filepath.Join(dir, "cache"), LogLevel: "warn", NotLoadCacheAtStart: true, UpdateCacheWhenEmpty: true, DisableUseSnapShot: true}
	if os.Getenv("DUBBO_TEST_NACOS_AUTH") == "1" {
		cfg.Username = "nacos"
		cfg.Password = "disposable"
	}
	return cfg
}

func disposableNaming(t *testing.T) naming_client.INamingClient {
	t.Helper()
	dir := t.TempDir()
	client, err := clients.NewNamingClient(vo.NacosClientParam{
		ServerConfigs: []constant.ServerConfig{{IpAddr: "127.0.0.1", Port: 8848}},
		ClientConfig:  disposableNacosConfig(dir),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.CloseClient)
	return client
}

func runManaged(t *testing.T, mode string) {
	cp := os.Getenv("DUBBO_PROBE_CLASSPATH")
	if cp == "" {
		t.Skip("set DUBBO_PROBE_CLASSPATH to the built probe and its runtime libraries")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	p := newPlatform()
	dir := t.TempDir()
	prefix := filepath.Join(dir, "ads")
	listener, err := net.Listen("unix", prefix)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ads := grpc.NewServer()
	fixture := &fixtureADS{}
	center := os.Getenv("DUBBO_TEST_METADATA_CENTER")
	injectedCenter := center
	if os.Getenv("DUBBO_TEST_MISSING_CLIENT") == "1" {
		injectedCenter = "nacos://127.0.0.1:8848"
	}
	legacy := os.Getenv("DUBBO_TEST_LEGACY_AGENT") == "1"
	var hintsSent, mappingRead atomic.Bool
	source := istio.SourceKubernetes
	if os.Getenv("DUBBO_TEST_KUBERNETES_SOURCE") == "1" {
		// Keep the default Kubernetes discovery source with an independent report.
	} else if os.Getenv("DUBBO_DISPOSABLE_ZOOKEEPER") == "1" {
		registry := testZooKeeper(t, mode)
		p.Cluster = mode
		p.ZooKeeper = registry
		source = istio.SourceZooKeeper
		fixture.platform = p
	} else if center == "nacos://127.0.0.1:8848" {
		p.Nacos = disposableNaming(t)
		p.NacosGroup = "TEST_" + mode
		source = istio.SourceNacos
		fixture.platform = p
	}
	discoverypb.RegisterAggregatedDiscoveryServiceServer(ads, fixture)
	go ads.Serve(listener)
	defer ads.Stop()
	write := func(name string, data []byte) string {
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	root := &x509.Certificate{IsCA: true, BasicConstraintsValid: true, SerialNumber: big.NewInt(1), KeyUsage: x509.KeyUsageCertSign, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	root.Subject.CommonName = "test root"
	cert, err := x509.CreateCertificate(rand.Reader, root, root, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	ca := write("root", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert}))
	var agents []*workload.Agent
	roles := []string{"order", "inventory"}
	if mode == "provider-first" {
		roles[0], roles[1] = roles[1], roles[0]
	}
	for _, role := range roles {
		pod := examplePod(role+"-pod", role, "10.0.0.2", "v1", source)
		application := role
		if role == "inventory" {
			application += "-app"
			pod.Annotations = map[string]string{workload.Application: application}
		}
		if fixture.platform != nil {
			if _, err := p.Kube.CoreV1().Pods(p.Namespace).Create(ctx, pod, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
		}
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var d workload.Declaration
			if err := workload.Decode(r.Body, &d); err != nil || d.Application != application || r.Header.Get("Authorization") != "Bearer "+role {
				t.Errorf("invalid %s declaration: %v", role, err)
				w.WriteHeader(400)
				return
			}
			snap, err := p.Exchange(ctx, pod, d)
			if err != nil {
				t.Error(err)
				w.WriteHeader(500)
				return
			}
			if role == "order" {
				for _, b := range snap.Bindings {
					if b.Application == "inventory-app" && b.Target == "tri://inventory.apps.svc.cluster.local:50051" && len(snap.MetadataRevisions[b.Target].Revisions) > 0 {
						hintsSent.Store(true)
						for _, app := range d.MappingCandidates[b.Contract.Interface] {
							if app == b.Application {
								mappingRead.Store(true)
							}
						}
					}
				}
			}
			_ = json.NewEncoder(w).Encode(snap)
		}))
		defer server.Close()
		trust := write(role+"-ca", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
		agent, err := workload.NewAgent(server.URL, write(role+"-token", []byte(role)), trust)
		if err != nil {
			t.Fatal(err)
		}
		switch source {
		case istio.SourceZooKeeper:
			agent.Registration = &workload.ZooKeeperRegistration{Registry: testZooKeeper(t, mode), IP: pod.Status.PodIP, UID: string(pod.UID)}
		case istio.SourceNacos:
			agent.Registration = &workload.Registration{Client: disposableNaming(t), Group: p.NacosGroup, IP: pod.Status.PodIP, UID: string(pod.UID)}
		}
		agents = append(agents, agent)
		socket := filepath.Join(dir, role+".sock")
		agentDone := make(chan error, 1)
		sub, stop := context.WithCancel(ctx)
		var usedV2, usedV1 atomic.Bool
		observe := grpc.UnaryInterceptor(func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
			if legacy && info.FullMethod == wire.Workload_Sync_FullMethodName {
				return nil, status.Error(codes.Unimplemented, "v1-only agent")
			}
			response, err := handler(ctx, req)
			if info.FullMethod == "/dubbo.platform.v1.Workload/Sync" && err == nil {
				usedV1.Store(true)
			}
			if info.FullMethod == wire.Workload_Sync_FullMethodName && err == nil {
				usedV2.Store(true)
			}
			return response, err
		})
		go func() { agentDone <- agent.Serve(sub, socket, observe) }()
		defer func() {
			if usedV2.Load() == legacy || usedV1.Load() != legacy {
				t.Errorf("%s unexpected socket negotiation legacy=%t v1=%t v2=%t", role, legacy, usedV1.Load(), usedV2.Load())
			}
		}()
		defer func() {
			stop()
			if err := <-agentDone; err != nil {
				t.Error(err)
			}
		}()
		identity, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		uri, _ := url.Parse("spiffe://cluster.local/ns/apps/sa/" + role)
		leaf := &x509.Certificate{SerialNumber: big.NewInt(int64(len(agents) + 1)), URIs: []*url.URL{uri}, BasicConstraintsValid: true, NotBefore: root.NotBefore, NotAfter: root.NotAfter, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}}
		raw, err := x509.CreateCertificate(rand.Reader, leaf, root, identity.Public(), key)
		if err != nil {
			t.Fatal(err)
		}
		certPath := write(role+"-cert", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}))
		private, err := x509.MarshalPKCS8PrivateKey(identity)
		if err != nil {
			t.Fatal(err)
		}
		keyPath := write(role+"-key", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private}))
		bootstrap := write(role+".json", []byte(fmt.Sprintf(`{"node":{"id":%q},"xds_servers":[{"server_uri":"unix://%s","channel_creds":[{"type":"insecure"}],"server_features":["xds_v3"]}],"server_listener_resource_name_template":"xds.istio.io/grpc/lds/inbound/%%s","certificate_providers":{"default":{"plugin_name":"file_watcher","config":{"certificate_file":%q,"private_key_file":%q,"ca_certificate_file":%q}}}}`, role, prefix, certPath, keyPath, ca)))
		scenario := role
		opts := []string{"-XX:ActiveProcessorCount=2", "-Duser.home=" + dir}
		if mode == "mutual" {
			scenario = "mutual-" + role
			// Both processes run in one network namespace in this fixture.
			if role == "order" {
				opts = append(opts, "-Ddubbo.protocol.port=50052")
			}
		}
		cmd := exec.CommandContext(ctx, "java", append(opts, "-cp", cp, "org.apache.dubbo.xds.test.ManagedApplication", scenario, "", "demo")...)
		cmd.Env = append(os.Environ(), "GRPC_XDS_BOOTSTRAP="+bootstrap)
		for _, v := range injectedSDKEnv(t, pod, injectedCenter) {
			if v.Name == workloadSocketEnv && v.Value == workload.Socket {
				v.Value = socket // private UDS for each JVM in the shared test container
			}
			if v.ValueFrom != nil {
				// Resolve the same key references as kubelet on the disposable backend.
				ref := v.ValueFrom.SecretKeyRef
				if ref == nil || ref.Name != "metadata-digest" {
					t.Fatal("unexpected SDK Secret reference")
				}
				v.Value = map[string]string{"ZOOKEEPER_USERNAME": "sdk", "ZOOKEEPER_PASSWORD": "test-only", "NACOS_USERNAME": "nacos", "NACOS_PASSWORD": "disposable"}[ref.Key]
				if v.Value == "" {
					t.Fatal("unexpected SDK Secret key")
				}
			}
			cmd.Env = append(cmd.Env, v.Name+"="+v.Value)
		}
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err = cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait(); close(done) }()
		defer func() { _ = cmd.Process.Kill(); <-done }()
		for {
			select {
			case <-ctx.Done():
				t.Fatalf("timed out waiting for %s", role)
			case err := <-done:
				t.Fatalf("%s stopped: %v", role, err)
			case <-time.After(250 * time.Millisecond):
			}
			if agent.Ready() {
				if mode == "consumer-first" && role == "order" {
					records, err := p.Records(ctx)
					if err != nil {
						t.Fatal(err)
					}
					if len(records) != 1 || !records[0].Declaration.Started || len(records[0].Declaration.References) == 0 {
						continue
					}
					ref := records[0].Declaration.References[0]
					if ref.Group != "demo" || ref.Protocol != "tri" {
						t.Fatal("unexpected subscription", ref)
					}
				}
				break
			}
		}
	}
	for {
		records, err := p.Records(ctx)
		if err != nil {
			t.Fatal(err)
		}
		client, provider, payloadRead := false, false, false
		var backend Instance
		var receipt string
		for _, r := range records {
			if r.Declaration.SDKVersion == "" || r.Declaration.Capabilities != "triple-v1" {
				t.Fatal("missing SDK identity")
			}
			if r.Service == "inventory" && r.Declaration.Served != nil && r.Declaration.Served.Successful > 0 {
				if len(r.Declaration.MetadataRevision) != 32 {
					t.Fatal("missing provider metadata revision")
				}
				provider = true
				backend = Instance{incarnation: r.Declaration.Incarnation, Served: r.Declaration.Served, Available: true}
			}
			if r.Service == "order" {
				for _, report := range r.Declaration.Reports {
					if m := report.MetadataReads; m != nil && m.Confirmed > 0 && (center != "" && m.Center > 0 || center == "" && m.Direct > 0) {
						payloadRead = true
					}
					for _, d := range report.Destinations {
						if report.Route == "test-policy" && report.Ready && d.Logical.Successful > 0 && d.Successful > 0 {
							client = true
							receipt = d.LastHit
						}
					}
				}
			}
		}
		if client && provider && payloadRead && hintsSent.Load() && (center == "" || mappingRead.Load()) && matchesHit(backend, receipt) {
			if mode == "mutual" && !reverseHit(records) {
				select {
				case <-ctx.Done():
					t.Fatal("no reverse RPC receipt")
				case <-time.After(500 * time.Millisecond):
					continue
				}
			}
			if fixture.rejected.Load() {
				t.Fatal("xDS rejected")
			}
			if data, err := os.ReadFile("/tmp/reservation"); err != nil || len(data) != 36 {
				t.Fatal("missing matching business receipt")
			}
			if center != "" && mode == "consumer-first" {
				verifyMappingEvents(t, ctx, p, center)
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("missing correlated RPC evidence, client=%t provider=%t receipt=%t hints=%t mapping=%t payload=%t", client, provider, receipt != "", hintsSent.Load(), mappingRead.Load(), payloadRead)
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// Apply the same Deployment JSON patch as the webhook, starting without any
// application configuration. The provider uses an alias, the consumer uses app.
func injectedSDKEnv(t *testing.T, pod *core.Pod, center string) []core.EnvVar {
	t.Helper()
	i := Injector{Namespace: pod.Namespace, Image: "agent", Cluster: "local", Source: pod.Labels[workload.Source]}
	if i.Source == istio.SourceZooKeeper {
		i.ZooKeeperAddress = "127.0.0.1:2181"
	}
	if center != "" {
		u, err := url.Parse(center)
		if err != nil {
			t.Fatal(err)
		}
		i.ReportBackend = u.Scheme
		if u.Scheme == "nacos" {
			i.NacosAddress = u.Host
		} else {
			i.ZooKeeperAddress = u.Host
		}
		if u.Scheme == "zookeeper" || os.Getenv("DUBBO_TEST_NACOS_AUTH") == "1" {
			i.ReportSecret = "metadata-digest"
		}
	}
	if err := i.ValidateReport(); err != nil {
		t.Fatal(err)
	}
	dep := &apps.Deployment{ObjectMeta: metav1.ObjectMeta{Name: pod.Name, Namespace: pod.Namespace}}
	dep.Spec.Template.Labels = map[string]string{"app": pod.Labels[workload.Service]}
	dep.Spec.Template.Annotations = pod.DeepCopy().Annotations
	dep.Spec.Template.Spec.Containers = []core.Container{{Name: "sdk"}}
	raw, err := json.Marshal(dep)
	if err != nil {
		t.Fatal(err)
	}
	changes, err := i.mutate(dep)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(changes)
	if err != nil {
		t.Fatal(err)
	}
	ops, err := jsonpatch.DecodePatch(data)
	if err != nil {
		t.Fatal(err)
	}
	out, err := ops.Apply(raw)
	if err != nil {
		t.Fatal(err)
	}
	var admitted apps.Deployment
	if err = json.Unmarshal(out, &admitted); err != nil {
		t.Fatal(err)
	}
	return admitted.Spec.Template.Spec.Containers[0].Env
}

func reverseHit(records []Record) bool {
	var backend Instance
	var receipt string
	for _, r := range records {
		if r.Service == "order" {
			backend = Instance{incarnation: r.Declaration.Incarnation, Served: r.Declaration.Served, Available: r.Declaration.Ready}
		}
		if r.Service == "inventory" {
			for _, report := range r.Declaration.Reports {
				for _, d := range report.Destinations {
					if report.Ready && d.Logical.Successful > 0 && d.Successful > 0 {
						receipt = d.LastHit
					}
				}
			}
		}
	}
	data, err := os.ReadFile("/tmp/confirmation")
	return matchesHit(backend, receipt) && err == nil && len(data) == 36
}

type fixtureADS struct {
	discoverypb.UnimplementedAggregatedDiscoveryServiceServer
	rejected atomic.Bool
	platform *Platform
}

func (a *fixtureADS) StreamAggregatedResources(stream discoverypb.AggregatedDiscoveryService_StreamAggregatedResourcesServer) error {
	seen := map[string]string{}
	for {
		req, err := stream.Recv()
		if err != nil {
			return err
		}
		if req.ErrorDetail != nil {
			a.rejected.Store(true)
			return fmt.Errorf("rejected %s", req.TypeUrl)
		}
		names := strings.Join(req.ResourceNames, ",")
		if seen[req.TypeUrl] == names {
			continue
		}
		seen[req.TypeUrl] = names
		out := &discoverypb.DiscoveryResponse{TypeUrl: req.TypeUrl, Nonce: "1", VersionInfo: "1"}
		for _, name := range req.ResourceNames {
			msg, err := fixtureResource(req.TypeUrl, name)
			if err != nil {
				return err
			}
			if eds, ok := msg.(*endpointpb.ClusterLoadAssignment); ok && a.platform != nil {
				if err := a.resolveRegistry(stream.Context(), eds); err != nil {
					return err
				}
			}
			resource, err := anypb.New(msg)
			if err != nil {
				return err
			}
			out.Resources = append(out.Resources, resource)
		}
		if err = stream.Send(out); err != nil {
			return err
		}
	}
}

func fixtureResource(kind, name string) (proto.Message, error) {
	const selected = "outbound|50051||inventory.apps.svc.cluster.local"
	const hcm = `{"@type":"type.googleapis.com/envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager","statPrefix":"grpc","httpFilters":[{"name":"envoy.filters.http.router","typedConfig":{"@type":"type.googleapis.com/envoy.extensions.filters.http.router.v3.Router"}}],"routeConfig":{"name":"routes","virtualHosts":[{"name":"service","domains":["*"],"routes":[{"name":"test-policy","match":{"prefix":"/"},%s}]}]}}`
	const common = `{"tlsCertificateProviderInstance":{"instanceName":"default","certificateName":"default"},"validationContext":{"caCertificateProviderInstance":{"instanceName":"default","certificateName":"ROOTCA"}%s}}`
	var msg proto.Message
	var data string
	switch {
	case strings.HasSuffix(kind, ".Listener") && strings.HasPrefix(name, "xds.istio.io/"):
		msg = &listenerpb.Listener{}
		data = fmt.Sprintf(`{"name":%q,"address":{"socketAddress":{"address":"0.0.0.0","portValue":50051}},"filterChains":[{"transportSocket":{"name":"envoy.transport_sockets.tls","typedConfig":{"@type":"type.googleapis.com/envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext","requireClientCertificate":true,"commonTlsContext":%s}},"filters":[{"name":"envoy.filters.network.http_connection_manager","typedConfig":%s}]}]}`, name, fmt.Sprintf(common, ""), fmt.Sprintf(hcm, `"nonForwardingAction":{}`))
	case strings.HasSuffix(kind, ".Listener"):
		msg = &listenerpb.Listener{}
		data = fmt.Sprintf(`{"name":%q,"apiListener":{"apiListener":%s}}`, name, fmt.Sprintf(hcm, `"route":{"cluster":"`+selected+`"}`))
	case strings.HasSuffix(kind, ".Cluster"):
		msg = &clusterpb.Cluster{}
		data = fmt.Sprintf(`{"name":%q,"type":"EDS","edsClusterConfig":{"edsConfig":{"ads":{}}},"transportSocket":{"name":"envoy.transport_sockets.tls","typedConfig":{"@type":"type.googleapis.com/envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext","sni":"inventory.apps.svc.cluster.local","commonTlsContext":%s}}}`, name, fmt.Sprintf(common, `,"matchSubjectAltNames":[{"exact":"spiffe://cluster.local/ns/apps/sa/inventory"}]`))
	case strings.HasSuffix(kind, ".ClusterLoadAssignment"):
		msg = &endpointpb.ClusterLoadAssignment{}
		data = fmt.Sprintf(`{"clusterName":%q,"endpoints":[{"lbEndpoints":[{"endpoint":{"address":{"socketAddress":{"address":"127.0.0.1","portValue":50051}}}}]}]}`, name)
	default:
		return nil, fmt.Errorf("unexpected resource %s", kind)
	}
	if strings.Contains(name, "50052") {
		data = strings.NewReplacer("50051", "50052", "inventory.apps.svc.cluster.local", "order.apps.svc.cluster.local", "/sa/inventory", "/sa/order").Replace(data)
	}
	return msg, protojson.Unmarshal([]byte(data), msg)
}

// ADS is a fixture, but an endpoint must come from the real reconciler.
// Both JVMs share loopback, so translate only the validated synthetic Pod IP.
func (a *fixtureADS) resolveRegistry(ctx context.Context, eds *endpointpb.ClusterLoadAssignment) error {
	app := "inventory"
	if strings.Contains(eds.ClusterName, "50052") {
		app = "order"
	}
	socket := eds.Endpoints[0].LbEndpoints[0].GetEndpoint().Address.GetSocketAddress()
	return wait.PollUntilContextTimeout(ctx, 200*time.Millisecond, 45*time.Second, true, func(ctx context.Context) (bool, error) {
		p := a.platform
		if err := p.ReconcileAll(ctx); err != nil {
			return false, nil
		}
		obj, err := p.Dynamic.Resource(resourceFor("ServiceEntry")).Namespace(p.Namespace).Get(ctx, "dubbo-"+app, metav1.GetOptions{})
		if err != nil {
			return false, nil
		}
		endpoints, _, err := unstructured.NestedSlice(obj.Object, "spec", "endpoints")
		if err != nil || len(endpoints) != 1 {
			return false, err
		}
		ep := endpoints[0].(map[string]any)
		port, _, _ := unstructured.NestedInt64(ep, "ports", "grpc-triple")
		uid, _, _ := unstructured.NestedString(ep, "labels", podUIDLabel)
		tlsMode, _, _ := unstructured.NestedString(ep, "labels", "security.istio.io/tlsMode")
		if uid != app+"-pod" || ep["address"] != "10.0.0.2" || uint32(port) != socket.GetPortValue() || tlsMode != "istio" {
			return false, fmt.Errorf("unexpected registry ServiceEntry for %s", app)
		}
		return true, nil
	})
}

// Only called against test-sdk.sh's isolated loopback backends. Both transitions
// must reach the controller sooner than the 15s repair interval.
func verifyMappingEvents(t *testing.T, ctx context.Context, p *Platform, center string) {
	t.Helper()
	const key = "org.apache.dubbo.xds.test.ManagedApplication$Inventory"
	var set func(string) error
	switch center {
	case "nacos://127.0.0.1:8848":
		dir := t.TempDir()
		cfg, err := clients.NewConfigClient(vo.NacosClientParam{
			ServerConfigs: []constant.ServerConfig{{IpAddr: "127.0.0.1", Port: 8848}},
			ClientConfig:  disposableNacosConfig(dir),
		})
		if err != nil {
			t.Fatal(err)
		}
		defer cfg.CloseClient()
		set = func(value string) error {
			// NacosConfigServiceWrapper encodes nested Java interface names on the wire.
			param := vo.ConfigParam{DataId: strings.ReplaceAll(key, "$", "___"), Group: "mapping", Content: value}
			var ok bool
			var err error
			if value == "" {
				ok, err = cfg.DeleteConfig(param)
			} else {
				ok, err = cfg.PublishConfig(param)
			}
			if err != nil || !ok {
				return fmt.Errorf("updating disposable Nacos mapping: %v", err)
			}
			return nil
		}
	case "zookeeper://127.0.0.1:2181":
		c, _, err := zk.Connect([]string{"127.0.0.1:2181"}, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		path := "/dubbo/mapping/" + key
		if _, _, err := c.Get(path); err != zk.ErrNoAuth {
			t.Fatalf("mapping readable without SDK credentials: %v", err)
		}
		if err = c.AddAuth("digest", []byte("sdk:test-only")); err != nil {
			t.Fatal(err)
		}
		set = func(value string) error {
			if value == "" {
				return c.Delete(path, -1)
			}
			_, err := c.Create(path, []byte(value), 0, zk.AuthACL(zk.PermAll))
			return err
		}
	default:
		t.Fatal("not an isolated backend")
	}
	for _, value := range []string{"", "inventory-app"} {
		if err := set(value); err != nil {
			t.Fatal(err)
		}
		err := wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, 10*time.Second, true, func(ctx context.Context) (bool, error) {
			records, err := p.Records(ctx)
			if err != nil {
				return false, err
			}
			for _, r := range records {
				if r.Service == "order" {
					apps := r.Declaration.MappingCandidates[key]
					return len(apps) == 0 && value == "" || len(apps) == 1 && apps[0] == value, nil
				}
			}
			return false, nil
		})
		if err != nil {
			t.Fatalf("mapping event %q: %v", value, err)
		}
	}
	t.Log("observed mapping deletion and recreation")
}
