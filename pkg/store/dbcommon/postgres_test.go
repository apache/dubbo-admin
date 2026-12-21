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
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/core/store/index"
)

func TestPostgresZKMetadataRollback(t *testing.T) {
	dsn := os.Getenv("DUBBO_ADMIN_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set DUBBO_ADMIN_TEST_POSTGRES_DSN for PostgreSQL integration tests")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Exec("CREATE SCHEMA dubbo_long_key_test").Error)
	require.NoError(t, tx.Exec("SET LOCAL search_path TO dubbo_long_key_test").Error)

	openStore := func() *GormStore {
		t.Helper()
		store := NewGormStore(meshresource.ZKMetadataKind, "", &ConnectionPool{db: tx})
		require.NoError(t, store.Init(nil))
		return store
	}
	// The pre-upgrade store uses mesh/name for both tables.
	const mesh = "mesh"
	old := meshresource.NewZKMetadataResourceWithAttributes("/dubbo/metadata/app/provider/old", mesh)
	old.Spec.NodePath = old.Name
	require.NoError(t, openStore().Add(old))

	// Upgrade and store two distinct registrations sharing a long prefix.
	prefix := "/dubbo/demo.OrderService/providers/" + strings.Repeat("method%2C", 120)
	first := meshresource.ToZKMetadataResource(mesh, prefix+"one", "first")
	second := meshresource.ToZKMetadataResource(mesh, prefix+"two", "second")
	store := openStore()
	require.NoError(t, store.Add(first))
	require.NoError(t, store.Add(second))

	// Replay the old migration before rebuilding the mesh index. It used
	// varchar(255) on both tables, even if a newer version widened them.
	for _, table := range []string{"resources_zk_metadata", "resource_indices"} {
		require.NoError(t, tx.Exec("ALTER TABLE "+table+" ALTER COLUMN resource_key TYPE varchar(255) USING resource_key::varchar(255)").Error)
	}
	check := func(store *GormStore) {
		t.Helper()
		keys, err := store.IndexKeys(index.ByMeshIndex, mesh)
		require.NoError(t, err)
		require.ElementsMatch(t, []string{old.ResourceKey(), first.ResourceKey(), second.ResourceKey()}, keys)
		for _, want := range []*meshresource.ZKMetadataResource{old, first, second} {
			got, found, err := store.GetByKey(want.ResourceKey())
			require.NoError(t, err)
			require.True(t, found)
			resource := got.(*meshresource.ZKMetadataResource)
			require.Equal(t, want.Spec.NodePath, resource.Spec.NodePath)
			require.Equal(t, want.Spec.NodeData, resource.Spec.NodeData)
		}
	}
	check(openStore())

	// Re-upgrade. A change and a delete must still address the same nodes.
	store = openStore()
	check(store)
	first = meshresource.ToZKMetadataResource(mesh, prefix+"one", "updated")
	require.NoError(t, store.Update(first))
	check(store)
	require.NoError(t, store.Delete(meshresource.ToZKMetadataResource(mesh, prefix+"one", "")))
	keys, err := store.IndexKeys(index.ByMeshIndex, mesh)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{old.ResourceKey(), second.ResourceKey()}, keys)
}
