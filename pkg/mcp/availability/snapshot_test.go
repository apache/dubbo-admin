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
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/core/manager"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store/index"
)

type snapshotManager struct {
	manager.ResourceManager
	t    *testing.T
	list func(model.ResourceKind) ([]model.Resource, error)
}

func (m snapshotManager) ListByIndexes(kind model.ResourceKind, conditions []index.IndexCondition) ([]model.Resource, error) {
	require.Equal(m.t, []index.IndexCondition{{IndexName: index.ByMeshIndex, Value: "mesh-1", Operator: index.Equals}}, conditions)
	return m.list(kind)
}

type syncSourceFunc func(string) SyncState

func (f syncSourceFunc) DiscoverySyncState(mesh string) SyncState { return f(mesh) }

func TestReadSnapshotRequiresStableSynchronization(t *testing.T) {
	for _, changed := range []bool{false, true} {
		state := SyncState{InitialSyncComplete: true, Healthy: true, Generation: 2}
		source := syncSourceFunc(func(mesh string) SyncState { require.Equal(t, "mesh-1", mesh); return state })
		instance := meshresource.NewRPCInstanceResourceWithAttributes("orders-1", "mesh-1")
		metadata := meshresource.NewRPCInstanceMetadataResourceWithAttributes("orders@r1", "mesh-1")
		resources := snapshotManager{t: t, list: func(kind model.ResourceKind) ([]model.Resource, error) {
			if kind == meshresource.RPCInstanceKind {
				return []model.Resource{instance}, nil
			}
			require.Equal(t, meshresource.RPCInstanceMetadataKind, kind)
			if changed {
				state.Generation += 2
			}
			return []model.Resource{metadata}, nil
		}}
		snapshot, err := ReadSnapshot(resources, source, "mesh-1")
		require.NoError(t, err)
		require.Equal(t, []*meshresource.RPCInstanceResource{instance}, snapshot.Instances)
		require.Equal(t, []*meshresource.RPCInstanceMetadataResource{metadata}, snapshot.Metadata)
		if changed {
			require.Equal(t, SyncState{}, snapshot.Sync)
		} else {
			require.Equal(t, state, snapshot.Sync)
		}
		snapshot, err = ReadSnapshot(resources, nil, "mesh-1")
		require.NoError(t, err)
		require.False(t, snapshot.Sync.InitialSyncComplete)
	}
	resources := snapshotManager{t: t, list: func(model.ResourceKind) ([]model.Resource, error) { return nil, errors.New("store offline") }}
	_, err := ReadSnapshot(resources, nil, "mesh-1")
	require.ErrorContains(t, err, "store offline")
}

func TestPublishedDowntimeStartsBeforeFirstRequest(t *testing.T) {
	tools := []*meshproto.MCPToolBinding{{
		ToolId: "orders", Operation: &meshproto.MCPOperation{ServiceName: "orders", Protocol: "tri"},
	}}
	server := meshresource.NewMCPServerResourceWithAttributes("orders", "mesh-1")
	server.Spec = &meshproto.MCPServer{Published: &meshproto.MCPPublishedSnapshot{
		Revision: 1, Snapshot: &meshproto.MCPServerSnapshot{Tools: tools},
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	resources := snapshotManager{t: t, list: func(kind model.ResourceKind) ([]model.Resource, error) {
		if kind == meshresource.RPCInstanceMetadataKind {
			cancel() // Stop the watcher after its first snapshot.
		}
		if kind == meshresource.MCPServerKind {
			return []model.Resource{server}, nil
		}
		return nil, nil
	}}
	state := SyncState{InitialSyncComplete: true, Healthy: true}
	source := syncSourceFunc(func(string) SyncState { return state })
	idx := NewLiveServiceIndex(time.Minute)
	idx.Watch(ctx, resources, source, []string{"mesh-1"})
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	id := Identity{Mesh: "mesh-1", ServiceName: "orders"}
	observed, found := idx.Get(id, "tri")
	require.True(t, found)
	require.Equal(t, Inactive, observed.State)
	require.False(t, observed.InactiveSince.IsZero())

	firstRequest := Snapshot{Now: observed.InactiveSince.Add(61 * time.Second), Sync: state}
	require.Empty(t, idx.FilterTools("mesh-1", tools, firstRequest))

	state.Healthy = false
	require.NoError(t, idx.observePublished(resources, source, "mesh-1"))
	unknown, _ := idx.Get(id, "tri")
	require.Equal(t, Unknown, unknown.State)
	require.True(t, unknown.InactiveSince.IsZero())
	require.Equal(t, tools, idx.FilterTools("mesh-1", tools, firstRequest), "recovery restarts the grace period")
}
