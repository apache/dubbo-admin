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

package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/nacos-group/nacos-sdk-go/v2/clients"
	"github.com/nacos-group/nacos-sdk-go/v2/clients/naming_client"
	"github.com/nacos-group/nacos-sdk-go/v2/common/constant"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	"github.com/apache/dubbo-admin/pkg/controlplane/controller"
	"github.com/apache/dubbo-admin/pkg/controlplane/istio"
	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

func runPlatform(ctx context.Context, mode string, args []string) error {
	flags := flag.NewFlagSet(mode, flag.ContinueOnError)
	var p controller.Platform
	var i controller.Injector
	flags.StringVar(&i.Endpoint, "endpoint", "", "workload HTTPS origin")
	flags.StringVar(&i.ReportBackend, "metadata-center", "", "managed SDK metadata backend")
	flags.StringVar(&i.ReportSecret, "metadata-secret", "", "application metadata Secret in the managed namespace")
	flags.StringVar(&i.NacosAddress, "nacos", "", "Nacos host:port")
	flags.StringVar(&i.NacosNamespace, "nacos-namespace", "", "Nacos namespace")
	flags.StringVar(&i.NacosGroup, "nacos-group", "DEFAULT_GROUP", "Nacos service group")
	flags.StringVar(&i.NacosSecret, "nacos-secret", "", "Nacos credentials Secret in the application namespace")
	flags.StringVar(&i.ZooKeeperAddress, "zookeeper", "", "managed ZooKeeper host:port")
	flags.StringVar(&i.ZooKeeperSecret, "zookeeper-secret", "", "ZooKeeper registration Secret in the application namespace")
	flags.StringVar(&i.Namespace, "namespace", "dubbo-apps", "managed application namespace")
	flags.StringVar(&i.PullSecret, "image-pull-secret", "", "pull secret in managed namespace")
	flags.StringVar(&i.Image, "agent-image", "", "workload agent image")
	flags.StringVar(&i.Source, "source", istio.SourceKubernetes, "default discovery source")
	flags.StringVar(&p.Cluster, "cluster", "local", "cluster ID")
	flags.StringVar(&p.Network, "network", "local", "network ID")
	federation := flags.String("federation", "", "path to federation configuration directory")
	account := flags.String("admin-account", "", "authorized console service account (namespace:name)")
	ca := flags.String("ca", "", "workload controller CA")
	dual := flags.Bool("dual", false, "keep native Pod readiness independent of the secondary registry")
	token := flags.String("token", "", "projected Pod identity")
	cert := flags.String("cert", "/tls/tls.crt", "HTTPS certificate")
	key := flags.String("key", "/tls/tls.key", "HTTPS key")
	listen := flags.String("listen", ":8443", "HTTPS listen address")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || i.Endpoint == "" {
		return fmt.Errorf("specify -endpoint and no positional arguments")
	}
	i.Cluster = p.Cluster
	if err := i.ValidateReport(); err != nil {
		return err
	}
	var zoo *workload.ZooKeeperRegistry
	if i.ZooKeeperAddress != "" {
		if mode == "agent" && i.NacosAddress != "" {
			return fmt.Errorf("agent requires a single external registry")
		}
		user, password := os.Getenv("ZOOKEEPER_USERNAME"), os.Getenv("ZOOKEEPER_PASSWORD")
		if i.ZooKeeperSecret != "" && (user == "" || password == "") {
			return fmt.Errorf("missing ZooKeeper registration credentials")
		}
		var err error
		zoo, err = workload.OpenZooKeeper(i.ZooKeeperAddress, p.Cluster, i.Namespace, user, password)
		if err != nil {
			return err
		}
		defer zoo.Close()
		p.ZooKeeper = zoo
	}
	var registry naming_client.INamingClient
	if i.NacosAddress != "" {
		host, port, err := net.SplitHostPort(i.NacosAddress)
		n, parseErr := strconv.ParseUint(port, 10, 16)
		if err != nil || host == "" || parseErr != nil || n == 0 || n > 64535 || i.NacosGroup == "" {
			return fmt.Errorf("invalid Nacos configuration")
		}
		dir, err := os.MkdirTemp("", "dubbo-nacos-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		registry, err = clients.NewNamingClient(vo.NacosClientParam{
			ServerConfigs: []constant.ServerConfig{{IpAddr: host, Port: n}},
			ClientConfig: &constant.ClientConfig{NamespaceId: i.NacosNamespace, TimeoutMs: 4000,
				Username: os.Getenv("NACOS_USERNAME"), Password: os.Getenv("NACOS_PASSWORD"),
				LogDir: filepath.Join(dir, "logs"), CacheDir: filepath.Join(dir, "cache"), LogLevel: "warn",
				NotLoadCacheAtStart: true, UpdateCacheWhenEmpty: true, DisableUseSnapShot: true},
		})
		if err != nil {
			return err
		}
		defer registry.CloseClient()
	}
	if mode == "agent" {
		agent, err := workload.NewAgent(i.Endpoint, *token, *ca)
		if err != nil {
			return err
		}
		agent.Dual = *dual
		if zoo != nil {
			agent.Registration = &workload.ZooKeeperRegistration{Registry: zoo, IP: os.Getenv("POD_IP"), UID: os.Getenv("POD_UID")}
		} else if registry != nil {
			agent.Registration = &workload.Registration{Client: registry, Group: i.NacosGroup, IP: os.Getenv("POD_IP"), UID: os.Getenv("POD_UID")}
		}
		return agent.Serve(ctx, workload.Socket)
	}
	namespace, name, ok := strings.Cut(*account, ":")
	if !ok || len(validation.IsDNS1123Label(namespace)) != 0 || len(validation.IsDNS1123Subdomain(name)) != 0 ||
		len(validation.IsDNS1123Label(i.Namespace)) != 0 || i.Image == "" || p.Cluster == "" || p.Network == "" ||
		(i.Source != istio.SourceKubernetes && !(i.Source == istio.SourceNacos && registry != nil) && !(i.Source == istio.SourceZooKeeper && zoo != nil)) {
		return fmt.Errorf("invalid platform namespace, identity, image or source")
	}
	cfg, err := kubeConfig("in-cluster")
	if err != nil {
		return err
	}
	cfg.QPS = 80
	cfg.Burst = 160
	cfg.Timeout = 0 // watches use their own server timeouts
	p.Installation = namespace
	p.Namespace, p.Nacos, p.NacosGroup = i.Namespace, registry, i.NacosGroup
	p.Kube, err = kubernetes.NewForConfig(cfg)
	if err != nil {
		return err
	}
	p.Dynamic, err = dynamic.NewForConfig(cfg)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc(workload.SyncPath, p.Sync)
	mux.Handle("/inject", i)
	mux.Handle(controller.OperationPath, p.Operations("system:serviceaccount:"+*account))
	mux.Handle("/metrics", p.Metrics("system:serviceaccount:"+namespace+":dubbo-monitor"))
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	srv := http.Server{Addr: *listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second,
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			pair, err := tls.LoadX509KeyPair(*cert, *key)
			return &pair, err
		}}}
	identity, err := os.Hostname()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 3)
	if *federation != "" {
		data, err := os.ReadFile(filepath.Join(*federation, "link.json"))
		if err != nil {
			return err
		}
		var link controller.Link
		if err = workload.Decode(bytes.NewReader(data), &link); err != nil {
			return err
		}
		server, err := p.Peer(link, *federation)
		if err != nil {
			return err
		}
		defer server.Close()
		go func() { done <- server.ListenAndServeTLS("", "") }()
	}
	go func() { done <- p.Run(ctx, identity) }()
	go func() { done <- srv.ListenAndServeTLS("", "") }()
	err = <-done
	cancel()
	shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	_ = srv.Shutdown(shutdown)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
