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

// Command dubbo-controller reconciles a Triple service across two stock Istio installations.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/nacos-group/nacos-sdk-go/v2/clients"
	"github.com/nacos-group/nacos-sdk-go/v2/common/constant"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/apache/dubbo-admin/pkg/controlplane/controller"
	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, flag.ErrHelp) {
		log.Fatal(err)
	}
}

func readExport(r io.Reader) (controller.Export, error) {
	var e controller.Export
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&e); err != nil {
		return e, err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return e, fmt.Errorf("expected one export document")
	}
	return e, e.Validate()
}

func kubeConfig(path string) (*rest.Config, error) {
	if path == "" {
		return nil, fmt.Errorf("specify a kubeconfig file or in-cluster")
	}
	var cfg *rest.Config
	var err error
	if path == "in-cluster" {
		cfg, err = rest.InClusterConfig()
	} else {
		cfg, err = clientcmd.BuildConfigFromFlags("", path)
	}
	if err != nil {
		return nil, err
	}
	cfg.Timeout = 15 * time.Second
	cfg.UserAgent = "dubbo-controller"
	return cfg, nil
}

func run(ctx context.Context, args []string, output io.Writer) error {
	if len(args) > 0 {
		switch args[0] {
		case "serve", "agent":
			return runPlatform(ctx, args[0], args[1:])
		case "ready":
			return workload.CheckReady(ctx, workload.Socket)
		}
	}
	flags := flag.NewFlagSet("dubbo-controller", flag.ContinueOnError)
	config := flags.String("config", "", "path to one gateway export JSON document")
	provider := flags.String("provider-kubeconfig", "", "provider kubeconfig path or in-cluster")
	consumer := flags.String("consumer-kubeconfig", "", "consumer kubeconfig path or in-cluster (required for publication)")
	apply := flags.Bool("apply", false, "publish to both clusters instead of printing the plan")
	interval := flags.Duration("interval", 0, "reconcile period, zero runs once")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *config == "" || *interval < 0 || flags.NArg() != 0 {
		return fmt.Errorf("provide -config and a nonnegative -interval")
	}
	f, err := os.Open(*config)
	if err != nil {
		return err
	}
	e, err := readExport(f)
	f.Close()
	if err != nil {
		return err
	}
	pc, err := kubeConfig(*provider)
	if err != nil {
		return fmt.Errorf("provider: %w", err)
	}
	var c controller.Controller
	c.Sources.Kubernetes, err = kubernetes.NewForConfig(pc)
	if err != nil {
		return err
	}
	if *apply {
		cc, err := kubeConfig(*consumer)
		if err != nil {
			return fmt.Errorf("consumer: %w", err)
		}
		if pc.Host == cc.Host && e.Provider == e.Consumer {
			return fmt.Errorf("provider and consumer must have distinct cluster or namespace targets")
		}
		c.Provider, err = dynamic.NewForConfig(pc)
		if err != nil {
			return err
		}
		c.Consumer, err = dynamic.NewForConfig(cc)
		if err != nil {
			return err
		}
	}
	if n := e.Nacos; n != nil {
		dir, err := os.MkdirTemp("", "dubbo-controller-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		registry, err := clients.NewNamingClient(vo.NacosClientParam{
			ServerConfigs: []constant.ServerConfig{{IpAddr: n.Host, Port: n.Port}},
			ClientConfig: &constant.ClientConfig{NamespaceId: n.Namespace, TimeoutMs: 5000,
				Username: os.Getenv("NACOS_USERNAME"), Password: os.Getenv("NACOS_PASSWORD"),
				LogDir: filepath.Join(dir, "logs"), CacheDir: filepath.Join(dir, "cache"), LogLevel: "warn",
				NotLoadCacheAtStart: true, UpdateCacheWhenEmpty: true, DisableUseSnapShot: true},
		})
		if err != nil {
			return fmt.Errorf("create Nacos client: %w", err)
		}
		defer registry.CloseClient()
		c.Sources.Nacos = registry
	}
	for {
		plan, err := c.Reconcile(ctx, e, *apply)
		if err != nil {
			if *interval == 0 {
				return err
			}
			log.Printf("export %s failed, retrying in %s: %v", e.ID, *interval, err)
		} else if *apply {
			log.Printf("reconciled %s with %d provider and %d consumer resources", e.ID, len(plan.Provider), len(plan.Consumer))
		} else if err := json.NewEncoder(output).Encode(plan); err != nil {
			return err
		}
		if *interval == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(*interval):
		}
	}
}
