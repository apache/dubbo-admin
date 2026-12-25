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

// Command dubbo-agent serves the Workload API over the application Pod's Unix socket.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/apache/dubbo-admin/app/internal/registry"
	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:], workload.Socket); err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, flag.ErrHelp) {
		log.Fatal(err)
	}
}

func run(ctx context.Context, args []string, socket string) error {
	if len(args) == 1 && args[0] == "ready" {
		return workload.CheckReady(ctx, socket)
	}
	flags := flag.NewFlagSet("dubbo-agent", flag.ContinueOnError)
	endpoint := flags.String("endpoint", "", "workload HTTPS origin")
	ca := flags.String("ca", "", "workload controller CA")
	token := flags.String("token", "", "projected Pod identity")
	dual := flags.Bool("dual", false, "keep native Pod readiness independent of the secondary registry")
	nacos := flags.String("nacos", "", "Nacos host:port")
	group := flags.String("nacos-group", "DEFAULT_GROUP", "Nacos service group")
	tenant := flags.String("nacos-namespace", "", "Nacos namespace")
	zk := flags.String("zookeeper", "", "managed ZooKeeper host:port")
	secret := flags.String("zookeeper-secret", "", "ZooKeeper registration Secret")
	namespace := flags.String("namespace", "dubbo-apps", "managed application namespace")
	cluster := flags.String("cluster", "local", "cluster ID")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *endpoint == "" || *ca == "" || *token == "" {
		return fmt.Errorf("specify -endpoint, -ca and -token and no positional arguments")
	}
	if *nacos != "" && *zk != "" {
		return fmt.Errorf("agent requires a single external registry")
	}
	agent, err := workload.NewAgent(*endpoint, *token, *ca)
	if err != nil {
		return err
	}
	agent.Dual = *dual
	ip, uid := os.Getenv("POD_IP"), os.Getenv("POD_UID")
	if *zk != "" {
		zoo, err := registry.OpenZooKeeper(*zk, *cluster, *namespace, *secret)
		if err != nil {
			return err
		}
		defer zoo.Close()
		agent.Registration = &workload.ZooKeeperRegistration{Registry: zoo, IP: ip, UID: uid}
	} else if *nacos != "" {
		client, closeClient, err := registry.OpenNacos(*nacos, *tenant, *group)
		if err != nil {
			return err
		}
		defer closeClient()
		agent.Registration = &workload.Registration{Client: client, Group: *group, IP: ip, UID: uid}
	}
	return agent.Serve(ctx, socket)
}
