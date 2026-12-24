/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements.  See the NOTICE file distributed with
 * this work for additional information regarding copyright ownership.
 * The ASF licenses this file to You under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with
 * the License.  You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package dbcommon

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	storecfg "github.com/apache/dubbo-admin/pkg/config/store"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/core/store"
	"github.com/apache/dubbo-admin/pkg/core/store/index"
)

func setupConditionalStore(t *testing.T) *GormStore {
	t.Helper()
	file, err := os.CreateTemp("", fmt.Sprintf("mcp-cas-%s-*.db", t.Name()))
	require.NoError(t, err)
	require.NoError(t, file.Close())

	pool, err := NewConnectionPool(
		sqlite.Open(file.Name()),
		storecfg.MySQL,
		t.Name(),
		DefaultConnectionPoolConfig(),
	)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, pool.Close())
		require.NoError(t, os.Remove(file.Name()))
	})

	result := NewGormStore(meshresource.MCPServerKind, t.Name(), pool)
	require.NoError(t, result.Init(nil))
	return result
}

func TestGormConditionalMutations(t *testing.T) {
	managed := setupConditionalStore(t)
	conditional := any(managed).(store.ConditionalResourceStore)

	resource := meshresource.NewMCPServerResourceWithAttributes("server-1", "mesh-1")
	require.NoError(t, managed.Add(resource))
	require.NotEmpty(t, resource.UID)
	require.NotEmpty(t, resource.ResourceVersion)

	updated := resource.DeepCopyObject().(*meshresource.MCPServerResource)
	updated.Spec.Draft = &meshproto.MCPServerSnapshot{DisplayName: "Orders"}
	require.NoError(t, conditional.CompareAndSwap(updated, resource.ResourceVersion))
	require.NotEqual(t, resource.ResourceVersion, updated.ResourceVersion)
	require.Equal(t, resource.UID, updated.UID)

	stale := resource.DeepCopyObject().(*meshresource.MCPServerResource)
	err := conditional.CompareAndSwap(stale, resource.ResourceVersion)
	require.True(t, errors.Is(err, store.ErrorResourceConflict("", "", "")))

	item, exists, err := managed.GetByKey(updated.ResourceKey())
	require.NoError(t, err)
	require.True(t, exists)
	require.Equal(t, updated.ResourceVersion, item.(*meshresource.MCPServerResource).ResourceVersion)
	require.Equal(t, "Orders", item.(*meshresource.MCPServerResource).Spec.Draft.DisplayName)
	listed := managed.List()
	require.Len(t, listed, 1)
	require.Equal(t, updated.ResourceVersion, listed[0].(*meshresource.MCPServerResource).ResourceVersion)

	require.NoError(t, conditional.CompareAndDelete(updated, updated.ResourceVersion))
	_, exists, err = managed.GetByKey(updated.ResourceKey())
	require.NoError(t, err)
	require.False(t, exists)

	replacement := meshresource.NewMCPServerResourceWithAttributes(resource.Name, resource.Mesh)
	require.NoError(t, managed.Add(replacement))
	require.NotEqual(t, resource.UID, replacement.UID)
	require.ErrorIs(t, conditional.CompareAndDelete(resource, resource.ResourceVersion), store.ErrorResourceConflict("", "", ""))
	require.NoError(t, conditional.CompareAndDelete(replacement, replacement.ResourceVersion))
}

func TestOversizedConditionalUpdatePreservesVersion(t *testing.T) {
	managed := setupConditionalStore(t)
	server := meshresource.NewMCPServerResourceWithAttributes("orders", "mesh")
	require.NoError(t, managed.Add(server))
	version := server.ResourceVersion

	// SQLite does not enforce MySQL TEXT limits. Both the preflight and the
	// actual conditional write must reject this multi-byte payload.
	server.Spec.Draft = &meshproto.MCPServerSnapshot{Description: strings.Repeat("订", 22000)}
	require.ErrorContains(t, managed.ValidateUpdateSize(server), "MySQL TEXT")
	require.ErrorContains(t, managed.CompareAndSwap(server, version), "MySQL TEXT")
	require.Equal(t, version, server.ResourceVersion)
	server.Spec.Draft.Description = "fits"
	require.NoError(t, managed.CompareAndSwap(server, version))
	require.NotEqual(t, version, server.ResourceVersion)
}

func TestGormLegacyVersionSurvivesUpgrade(t *testing.T) {
	managed := setupConditionalStore(t)
	legacy := meshresource.NewMCPServerResourceWithAttributes("orders", "mesh")
	resource, err := FromResource(legacy)
	require.NoError(t, err)
	row := &VersionedResourceModel{ResourceModel: *resource, Version: 7}
	require.NoError(t, managed.pool.GetDB().Scopes(TableScope(row.ResourceKind)).Create(row).Error)
	item, exists, err := managed.GetByKey(legacy.ResourceKey())
	require.NoError(t, err)
	require.True(t, exists)
	current := item.(*meshresource.MCPServerResource)
	require.Equal(t, "7", current.ResourceVersion)
	require.NoError(t, managed.CompareAndSwap(current, "7"))
	require.Equal(t, "8", current.ResourceVersion)
	require.NoError(t, managed.CompareAndDelete(current, "8"))
}

func TestGormVersionColumnOnlyForVersionedResources(t *testing.T) {
	managed := setupConditionalStore(t)
	require.True(t, hasSQLiteColumn(t, managed, TableNameForKind(meshresource.MCPServerKind.ToString()), "version"))
	require.Error(t, managed.Replace(nil, ""))
	credentialStore := NewGormStore(meshresource.MCPCredentialKind, t.Name()+"-credential", managed.pool)
	require.NoError(t, credentialStore.Init(nil))
	require.True(t, hasSQLiteColumn(t, managed, TableNameForKind(meshresource.MCPCredentialKind.ToString()), "version"))

	ordinary := NewGormStore(meshresource.ApplicationKind, t.Name()+"-application", managed.pool)
	require.NoError(t, ordinary.Init(nil))
	require.False(t, hasSQLiteColumn(t, managed, TableNameForKind(meshresource.ApplicationKind.ToString()), "version"))
}

func TestGormCredentialRevokeDoesNotAffectOtherCredentials(t *testing.T) {
	managed := setupConditionalStore(t)
	credentials := NewGormStore(meshresource.MCPCredentialKind, t.Name()+"-credential", managed.pool)
	require.NoError(t, credentials.Init(nil))
	first := meshresource.NewMCPCredentialResourceWithAttributes("first", "mesh-1")
	first.Spec.ServerId = "server-1"
	second := meshresource.NewMCPCredentialResourceWithAttributes("second", "mesh-1")
	second.Spec.ServerId = "server-1"
	require.NoError(t, credentials.Add(first))
	require.NoError(t, credentials.Add(second))
	revoked := first.DeepCopyObject().(*meshresource.MCPCredentialResource)
	revoked.Spec.Status = "revoked"
	conditional := any(credentials).(store.ConditionalResourceStore)
	require.NoError(t, conditional.CompareAndSwap(revoked, first.ResourceVersion))
	require.NotEqual(t, first.ResourceVersion, revoked.ResourceVersion)
	require.ErrorIs(t, conditional.CompareAndSwap(first, first.ResourceVersion), store.ErrorResourceConflict("", "", ""))
	item, exists, err := credentials.GetByKey(second.ResourceKey())
	require.NoError(t, err)
	require.True(t, exists)
	require.Equal(t, second.ResourceVersion, item.(*meshresource.MCPCredentialResource).ResourceVersion)
	require.Empty(t, item.(*meshresource.MCPCredentialResource).Spec.Status)
}

func TestGormVersionedReadsAcrossStoreInstances(t *testing.T) {
	serverA := setupConditionalStore(t)
	serverB := NewGormStore(meshresource.MCPServerKind, t.Name()+"-server-b", serverA.pool)
	require.NoError(t, serverB.Init(nil))
	credentialA := NewGormStore(meshresource.MCPCredentialKind, t.Name()+"-credential-a", serverA.pool)
	credentialB := NewGormStore(meshresource.MCPCredentialKind, t.Name()+"-credential-b", serverA.pool)
	require.NoError(t, credentialA.Init(nil))
	require.NoError(t, credentialB.Init(nil))

	server := meshresource.NewMCPServerResourceWithAttributes("server-1", "mesh-1")
	require.NoError(t, serverA.Add(server))
	first := server.DeepCopyObject().(*meshresource.MCPServerResource)
	first.Spec.Draft = &meshproto.MCPServerSnapshot{Description: "first publish"}
	require.NoError(t, serverA.CompareAndSwap(first, server.ResourceVersion))
	stale := server.DeepCopyObject().(*meshresource.MCPServerResource)
	require.ErrorIs(t, serverB.CompareAndSwap(stale, server.ResourceVersion), store.ErrorResourceConflict("", "", ""))

	credential := meshresource.NewMCPCredentialResourceWithAttributes("credential-1", "mesh-1")
	credential.Spec.ServerId = "server-1"
	credential.Spec.Status = "active"
	require.NoError(t, credentialA.Add(credential))
	seenOnB, exists, err := credentialB.GetByKey(credential.ResourceKey())
	require.NoError(t, err)
	require.True(t, exists)
	require.Equal(t, "active", seenOnB.(*meshresource.MCPCredentialResource).Spec.Status)
	revoked := credential.DeepCopyObject().(*meshresource.MCPCredentialResource)
	revoked.Spec.Status = "revoked"
	require.NoError(t, credentialA.CompareAndSwap(revoked, credential.ResourceVersion))
	seenOnB, exists, err = credentialB.GetByKey(credential.ResourceKey())
	require.NoError(t, err)
	require.True(t, exists)
	require.Equal(t, "revoked", seenOnB.(*meshresource.MCPCredentialResource).Spec.Status)
	require.Equal(t, revoked.ResourceVersion, seenOnB.(*meshresource.MCPCredentialResource).ResourceVersion)

	second := meshresource.NewMCPCredentialResourceWithAttributes("credential-2", "mesh-1")
	second.Spec.ServerId = "server-1"
	require.NoError(t, credentialA.Add(second))
	listed, err := credentialB.GetByKeys([]string{second.ResourceKey(), credential.ResourceKey()})
	require.NoError(t, err)
	require.Len(t, listed, 2)
	require.Equal(t, second.ResourceKey(), listed[0].ResourceKey())
	require.Equal(t, credential.ResourceKey(), listed[1].ResourceKey())
}

func TestGormServerDeleteCascadesCredentials(t *testing.T) {
	server := setupConditionalStore(t)
	credentials := NewGormStore(meshresource.MCPCredentialKind, t.Name()+"-credentials", server.pool)
	require.NoError(t, credentials.Init(nil))
	first := meshresource.NewMCPServerResourceWithAttributes("first", "mesh-1")
	other := meshresource.NewMCPServerResourceWithAttributes("other", "mesh-1")
	require.NoError(t, server.Add(first))
	require.NoError(t, server.Add(other))
	// Cross the batch boundary during both index rebuild and deletion.
	for i := range 101 {
		credential := meshresource.NewMCPCredentialResourceWithAttributes(fmt.Sprint(i), "mesh-1")
		credential.Spec.ServerId = "first"
		require.NoError(t, credentials.AddWithParent(first, server, credential))
	}
	kept := meshresource.NewMCPCredentialResourceWithAttributes("kept", "mesh-1")
	kept.Spec.ServerId = "other"
	require.NoError(t, credentials.AddWithParent(other, server, kept))
	require.NoError(t, credentials.backfillIndices())
	conditions := []index.IndexCondition{
		{IndexName: index.ByMeshIndex, Value: "mesh-1", Operator: index.Equals},
		{IndexName: index.ByMCPCredentialServerID, Value: "first", Operator: index.Equals},
	}
	before, err := credentials.ListByIndexes(conditions)
	require.NoError(t, err)
	require.Len(t, before, 101)
	require.ErrorIs(t, server.CompareAndDeleteWithDependents(first, "2", credentials, conditions), store.ErrorResourceConflict("", "", ""))
	// Simulate a previously interrupted index rebuild. The primary row
	// remains valid and must be included in the cascade.
	require.NoError(t, server.pool.GetDB().Where("resource_kind = ? AND resource_key = ?",
		meshresource.MCPCredentialKind.ToString(), "mesh-1/0").Delete(&ResourceIndexModel{}).Error)
	require.NoError(t, server.CompareAndDeleteWithDependents(first, first.ResourceVersion, credentials, conditions))
	_, exists, err := credentials.GetByKey("mesh-1/0")
	require.NoError(t, err)
	require.False(t, exists)
	removed, err := credentials.ListByIndexes(conditions)
	require.NoError(t, err)
	require.Empty(t, removed)
	item, exists, err := credentials.GetByKey(kept.ResourceKey())
	require.NoError(t, err)
	require.True(t, exists)
	require.Equal(t, "other", item.(*meshresource.MCPCredentialResource).Spec.ServerId)
	late := meshresource.NewMCPCredentialResourceWithAttributes("late", "mesh-1")
	late.Spec.ServerId = "first"
	require.Error(t, credentials.AddWithParent(first, server, late))
}

func TestGormCascadeWithDamagedCredential(t *testing.T) {
	servers := setupConditionalStore(t)
	credentials := NewGormStore(meshresource.MCPCredentialKind, t.Name()+"-credentials", servers.pool)
	require.NoError(t, credentials.Init(nil))
	first := meshresource.NewMCPServerResourceWithAttributes("first", "mesh")
	other := meshresource.NewMCPServerResourceWithAttributes("other", "mesh")
	require.NoError(t, servers.Add(first))
	require.NoError(t, servers.Add(other))
	child := meshresource.NewMCPCredentialResourceWithAttributes("agent", "mesh")
	child.Spec.ServerId = first.Name
	require.NoError(t, credentials.AddWithParent(first, servers, child))
	db := servers.pool.GetDB()
	require.NoError(t, db.Scopes(TableScope(credentials.kind.ToString())).Model(&ResourceModel{}).
		Where("resource_key = ?", child.ResourceKey()).Update("data", "{").Error)

	remove := func(parent *meshresource.MCPServerResource) error {
		return servers.CompareAndDeleteWithDependents(parent, parent.ResourceVersion, credentials, []index.IndexCondition{
			{IndexName: index.ByMeshIndex, Value: parent.Mesh, Operator: index.Equals},
			{IndexName: index.ByMCPCredentialServerID, Value: parent.Name, Operator: index.Equals},
		})
	}
	// An unreadable credential must never be left behind for a replacement
	// of its owner. Its last known owner must survive an index rebuild.
	require.Error(t, remove(first))
	require.NoError(t, credentials.backfillIndices())
	ambiguous := &ResourceIndexModel{
		ResourceKind: credentials.kind.ToString(), ResourceKey: child.ResourceKey(),
		IndexName: index.ByMCPCredentialServerID, IndexValue: "third",
	}
	require.NoError(t, db.Create(ambiguous).Error)
	require.Error(t, remove(other))
	require.NoError(t, db.Delete(ambiguous).Error)
	require.NoError(t, remove(other))
	require.Error(t, remove(first))
	require.NoError(t, db.Where("resource_kind = ? AND resource_key = ?",
		credentials.kind.ToString(), child.ResourceKey()).Delete(&ResourceIndexModel{}).Error)
	require.Error(t, remove(first))
	require.NoError(t, db.Scopes(TableScope(credentials.kind.ToString())).Model(&ResourceModel{}).
		Where("resource_key = ?", child.ResourceKey()).Update("data", "{}").Error)
	require.Error(t, remove(first))
	_, exists, err := servers.GetByKey(first.ResourceKey())
	require.NoError(t, err)
	require.True(t, exists)
}

func hasSQLiteColumn(t *testing.T, managed *GormStore, table, name string) bool {
	t.Helper()
	var columns []struct {
		Name string `gorm:"column:name"`
	}
	require.NoError(t, managed.pool.GetDB().Raw("PRAGMA table_info("+table+")").Scan(&columns).Error)
	for _, column := range columns {
		if column.Name == name {
			return true
		}
	}
	return false
}

func TestAddWithParentRejectsRecreatedServer(t *testing.T) {
	servers := setupConditionalStore(t)
	children := NewGormStore(meshresource.MCPCredentialKind, t.Name()+"-credentials", servers.pool)
	require.NoError(t, children.Init(nil))
	old := meshresource.NewMCPServerResourceWithAttributes("support", "demo")
	require.NoError(t, servers.Add(old))
	require.NoError(t, servers.CompareAndDelete(old, old.ResourceVersion))
	current := meshresource.NewMCPServerResourceWithAttributes(old.Name, old.Mesh)
	require.NoError(t, servers.Add(current))
	require.NotEqual(t, old.UID, current.UID)
	key := meshresource.NewMCPCredentialResourceWithAttributes("agent", old.Mesh)
	key.Spec.ServerId = old.Name
	require.ErrorIs(t, children.AddWithParent(old, servers, key), store.ErrorResourceConflict("", "", ""))
	_, exists, err := children.GetByKey(key.ResourceKey())
	require.NoError(t, err)
	require.False(t, exists)
	require.NoError(t, children.AddWithParent(current, servers, key))
}
