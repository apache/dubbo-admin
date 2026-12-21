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

func TestPostgresLongResourceKeys(t *testing.T) {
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
	store := openStore()
	checkIndexes := func() {
		t.Helper()
		require.True(t, tx.Migrator().HasIndex("resources_zk_metadata", "idx_resources_zk_metadata_resource_key"))
		require.True(t, tx.Migrator().HasIndex("resource_indices", "idx_resource_key"))
	}
	checkIndexes()
	old := meshresource.NewZKMetadataResourceWithAttributes("/dubbo/old", "mesh")
	require.NoError(t, store.Add(old))
	// Simulate both columns from the original schema, with a row to preserve.
	for _, table := range []string{"resources_zk_metadata", "resource_indices"} {
		require.NoError(t, tx.Exec("ALTER TABLE "+table+" ALTER COLUMN resource_key TYPE varchar(255)").Error)
	}
	store = openStore()
	prefix := "/dubbo/demo.OrderService/providers/" + strings.Repeat("method%2C", 120)
	first := meshresource.NewZKMetadataResourceWithAttributes(prefix+"one", "mesh")
	second := meshresource.NewZKMetadataResourceWithAttributes(prefix+"two", "mesh")
	require.NoError(t, store.Add(first))
	require.NoError(t, store.Add(second))
	first.Labels = map[string]string{"version": "updated"}
	require.NoError(t, store.Update(first))
	store = openStore()
	checkIndexes()
	keys, err := store.IndexKeys(index.ByMeshIndex, "mesh")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{old.ResourceKey(), first.ResourceKey(), second.ResourceKey()}, keys)
	updated, exists, err := store.GetByKey(first.ResourceKey())
	require.NoError(t, err)
	require.True(t, exists)
	require.Equal(t, "updated", updated.(*meshresource.ZKMetadataResource).Labels["version"])
	require.NoError(t, store.Delete(first))
	keys, err = store.IndexKeys(index.ByMeshIndex, "mesh")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{old.ResourceKey(), second.ResourceKey()}, keys)
}
