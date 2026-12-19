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
	"strings"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/core/manager"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/core/store/index"
	"github.com/apache/dubbo-admin/pkg/mcp/repository"
)

type SyncStateSource interface {
	DiscoverySyncState(string) SyncState
}

// ReadSnapshot brackets the tool definitions and protocol evidence with the
// same discovery checks. Retry one overlapping update, never an RPC.
func ReadSnapshot(resources manager.ResourceManager, source SyncStateSource, mesh string, tools ...*meshproto.MCPToolBinding) (Snapshot, error) {
	conditions := []index.IndexCondition{{IndexName: index.ByMeshIndex, Value: mesh, Operator: index.Equals}}
	var snapshot Snapshot
	var err error
	for range 2 {
		if source != nil {
			snapshot.Sync = source.DiscoverySyncState(mesh)
		}
		snapshot.Providers, err = repository.ListToolProviders(resources, mesh, tools)
		if err != nil {
			return Snapshot{}, err
		}
		snapshot.Instances, err = manager.ListByIndexes[*meshresource.RPCInstanceResource](resources, meshresource.RPCInstanceKind, conditions)
		if err != nil {
			return Snapshot{}, err
		}
		snapshot.Metadata, err = manager.ListByIndexes[*meshresource.RPCInstanceMetadataResource](resources, meshresource.RPCInstanceMetadataKind, conditions)
		if err != nil {
			return Snapshot{}, err
		}
		if source == nil || source.DiscoverySyncState(mesh) == snapshot.Sync {
			return snapshot, nil
		}
	}
	// A mixed read cannot establish a new contract or an availability transition.
	snapshot.Sync = SyncState{}
	snapshot.Providers = nil
	snapshot.Unstable = true
	return snapshot, nil
}

// HasAvailableInterfaceRegistration reports whether the selected protocol and
// service identity have a live interface-level registration in this snapshot.
// Application revision metadata has no InstanceName and cannot establish this.
func (s Snapshot) HasAvailableInterfaceRegistration(identity Identity, protocol string) bool {
	for _, registration := range s.Metadata {
		if registration == nil || registration.Mesh != identity.Mesh || registration.Spec == nil ||
			registration.Spec.InstanceName == "" || !registration.Spec.GetAvailable() {
			continue
		}
		for _, service := range registration.Spec.Services {
			if matchesExport(identity, service) && strings.TrimSpace(service.Protocol) == protocol {
				return true
			}
		}
	}
	return false
}
