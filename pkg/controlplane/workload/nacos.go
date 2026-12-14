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
	"fmt"
	"net/netip"

	"github.com/nacos-group/nacos-sdk-go/v2/vo"
)

type Naming interface {
	RegisterInstance(vo.RegisterInstanceParam) (bool, error)
	DeregisterInstance(vo.DeregisterInstanceParam) (bool, error)
}

// Registration is intentionally scoped to the Pod, not the shared controller.
// Nacos removes the ephemeral instance even if the process is killed.
type Registration struct {
	Client         Naming
	IP, UID, Group string
	current        *vo.DeregisterInstanceParam
}

func (r *Registration) Publish(d Declaration) error {
	addr, err := netip.ParseAddr(r.IP)
	if err != nil || !addr.IsGlobalUnicast() || r.UID == "" || r.Group == "" || !d.Ready || r.Client == nil {
		return fmt.Errorf("missing registration identity")
	}
	key := vo.DeregisterInstanceParam{Ip: r.IP, Port: uint64(d.Port), ServiceName: d.Application, GroupName: r.Group, Ephemeral: true, Cluster: "DEFAULT"}
	if r.current != nil && *r.current == key {
		return nil
	}
	if err := r.Withdraw(); err != nil {
		return err
	}
	ok, err := r.Client.RegisterInstance(vo.RegisterInstanceParam{Ip: key.Ip, Port: key.Port, ServiceName: key.ServiceName, GroupName: key.GroupName,
		Enable: true, Healthy: true, Weight: 1, Ephemeral: true, ClusterName: key.Cluster,
		Metadata: map[string]string{"dubbo.apache.org/pod-uid": r.UID, "protocol": "tri", "security.istio.io/tlsMode": "istio"}})
	if err != nil || !ok {
		return fmt.Errorf("failed to register instance")
	}
	r.current = &key
	return nil
}

func (r *Registration) Withdraw() error {
	if r.current == nil {
		return nil
	}
	ok, err := r.Client.DeregisterInstance(*r.current)
	if err != nil || !ok {
		return fmt.Errorf("failed to deregister instance")
	}
	r.current = nil
	return nil
}
