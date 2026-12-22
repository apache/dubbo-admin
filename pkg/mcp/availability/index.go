/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements.  See the NOTICE file distributed with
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

package availability

import (
	"sort"
	"strings"
	"sync"
	"time"

	"dubbo.apache.org/dubbo-go/v3/common"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/core/discovery"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
)

type State string

const (
	Active   State = "ACTIVE"
	Inactive State = "INACTIVE"
	Unknown  State = "UNKNOWN"
)

type Identity struct {
	Mesh        string
	ServiceName string
	Group       string
	Version     string
}

type SyncState = discovery.SyncState

type Evidence struct {
	Complete  bool
	Available bool
	Protocols []string
}

// Track directory choice only while evaluating this snapshot. Application
// and interface registrations provide the same protocol evidence.
type serviceExports struct {
	Evidence
	viaInterface map[string]bool
}

type Result struct {
	Identity        Identity
	Protocol        string
	State           State
	InactiveSince   time.Time
	Evidence        Evidence
	PreferInterface bool
	generation      uint64
}

type Snapshot struct {
	Providers []*meshresource.ServiceProviderMetadataResource
	Instances []*meshresource.RPCInstanceResource
	Metadata  []*meshresource.RPCInstanceMetadataResource
	Sync      SyncState
	Now       time.Time
	Unstable  bool
}

// IndexSource shares one continuous view of discovery across HTTP handlers.
type IndexSource interface {
	SyncStateSource
	MCPAvailability() *LiveServiceIndex
}

type serviceKey struct {
	Identity
	protocol string
}

type LiveServiceIndex struct {
	grace time.Duration
	mu    sync.Mutex
	items map[serviceKey]Result
}

func NewLiveServiceIndex(grace time.Duration) *LiveServiceIndex {
	if grace <= 0 {
		grace = 60 * time.Second
	}
	return &LiveServiceIndex{grace: grace, items: make(map[serviceKey]Result)}
}

// ToolStates refreshes only published bindings. Group evidence by service
// outside the lock, then record one consistent observation for the request.
func (i *LiveServiceIndex) ToolStates(mesh string, tools []*meshproto.MCPToolBinding, snapshot Snapshot) map[string]Result {
	now := snapshot.Now
	if now.IsZero() {
		now = time.Now()
	}
	evidence := make(map[Identity]serviceExports)
	keys := make([]serviceKey, len(tools))
	for n, tool := range tools {
		if op := tool.GetOperation(); op != nil {
			id := Identity{Mesh: mesh, ServiceName: op.ServiceName, Group: op.Group, Version: op.Version}
			keys[n] = serviceKey{id, op.Protocol}
			if _, ok := evidence[id]; !ok {
				evidence[id] = protocolEvidence(id, snapshot)
			}
		}
	}

	states := make(map[string]Result, len(tools))
	i.mu.Lock()
	defer i.mu.Unlock()
	for n, tool := range tools {
		if tool.GetOperation() == nil {
			continue
		}
		key := keys[n]
		previous := i.items[key]
		// A mixed or delayed read cannot reverse a confirmed transition.
		if (snapshot.Unstable && previous.State != "") || (snapshot.Sync != (SyncState{}) && snapshot.Sync.Generation < previous.generation) {
			states[tool.ToolId] = previous
			continue
		}
		exports := evidence[key.Identity]
		result := evaluate(key.Identity, key.protocol, snapshot.Sync, exports)
		// An offline interval followed by a relist does not mean the provider
		// changed registration mode. Only a matching live export can change it.
		if _, known := exports.viaInterface[key.protocol]; !known {
			result.PreferInterface = previous.PreferInterface
		}
		result.generation = snapshot.Sync.Generation
		if result.State == Inactive {
			result.InactiveSince = now
			if previous.State == Inactive {
				result.InactiveSince = previous.InactiveSince
			}
		}
		i.items[key] = result
		states[tool.ToolId] = result
	}
	return states
}

func (i *LiveServiceIndex) Visible(result Result, now time.Time) bool {
	if result.State != Inactive || result.InactiveSince.IsZero() {
		return true
	}
	if now.IsZero() {
		now = time.Now()
	}
	return now.Sub(result.InactiveSince) <= i.grace
}

func Evaluate(snapshot Snapshot, identity Identity, protocol string) Result {
	return evaluate(identity, protocol, snapshot.Sync, protocolEvidence(identity, snapshot))
}

func ConfirmedProtocolIncompatibility(result Result) bool {
	if !result.Evidence.Complete || !result.Evidence.Available {
		return false
	}
	for _, protocol := range result.Evidence.Protocols {
		if protocol == result.Protocol {
			return false
		}
	}
	return true
}

func evaluate(identity Identity, protocol string, state SyncState, exports serviceExports) Result {
	viaInterface, available := exports.viaInterface[protocol]
	result := Result{
		Identity:        identity,
		Protocol:        protocol,
		State:           Unknown,
		Evidence:        exports.Evidence,
		PreferInterface: viaInterface,
	}
	if !state.InitialSyncComplete || !state.Healthy {
		return result
	}
	if available {
		result.State = Active
	} else if exports.Complete {
		result.State = Inactive
	}
	return result
}

func protocolEvidence(identity Identity, snapshot Snapshot) serviceExports {
	protocols := make(map[string]bool)
	complete := snapshot.Sync.InitialSyncComplete && snapshot.Sync.Healthy
	result := serviceExports{viaInterface: protocols}
	for _, instance := range snapshot.Instances {
		if instance == nil || instance.Spec == nil || instance.Mesh != identity.Mesh {
			continue
		}
		if instance.Spec.UnregisterTime != "" || (instance.Spec.Available != nil && !*instance.Spec.Available) {
			continue
		}
		exports, known := exportsForInstance(instance, snapshot.Metadata)
		if !known {
			complete = false
			continue
		}
		for _, export := range exports {
			if !matchesExport(identity, export, false) {
				continue
			}
			result.Available = true
			if value := strings.TrimSpace(export.Protocol); value != "" {
				protocols[value] = false
			} else {
				complete = false
			}
		}
	}
	for _, registration := range snapshot.Metadata {
		if registration == nil || registration.Spec == nil ||
			registration.Mesh != identity.Mesh || registration.Spec.InstanceName == "" {
			continue
		}
		if registration.Spec.Available == nil {
			complete = false
			continue
		}
		if !*registration.Spec.Available {
			continue
		}
		for _, export := range registration.Spec.Services {
			if !matchesExport(identity, export, true) {
				continue
			}
			result.Available = true
			if value := strings.TrimSpace(export.Protocol); value != "" {
				protocols[value] = true
			} else {
				complete = false
			}
		}
	}
	result.Complete = complete
	for protocol := range protocols {
		result.Protocols = append(result.Protocols, protocol)
	}
	sort.Strings(result.Protocols)
	return result
}

func matchesExport(id Identity, svc *meshproto.ServiceInfo, viaInterface bool) bool {
	if svc == nil || svc.Name != id.ServiceName || svc.Group != id.Group {
		return false
	}
	// Interface subscriptions use a literal version. Application directories
	// use the SDK service key, which treats 0.0.0 as the default version.
	if viaInterface {
		return svc.Version == id.Version
	}
	if !meshresource.ProviderEnabled(svc.Params["enabled"], svc.Params["disabled"], svc.Params["weight"]) {
		return false
	}
	return svc.Version == id.Version ||
		common.ServiceKey(svc.Name, svc.Group, svc.Version) == common.ServiceKey(id.ServiceName, id.Group, id.Version)
}

func exportsForInstance(
	instance *meshresource.RPCInstanceResource,
	metadata []*meshresource.RPCInstanceMetadataResource,
) ([]*meshproto.ServiceInfo, bool) {
	if instance.Spec.Revision == "" {
		return nil, false
	}
	for _, item := range metadata {
		if item == nil || item.Spec == nil || item.Mesh != instance.Mesh ||
			item.Spec.App != instance.Spec.AppName || item.Spec.Revision != instance.Spec.Revision {
			continue
		}
		exports := make([]*meshproto.ServiceInfo, 0, len(item.Spec.Services))
		for _, service := range item.Spec.Services {
			exports = append(exports, service)
		}
		return exports, true
	}
	return nil, false
}
