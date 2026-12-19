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
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"k8s.io/client-go/tools/cache"

	"github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store/index"
)

type openReplica func() *GormStore

func replicas(t *testing.T, dialector func() gorm.Dialector) openReplica {
	t.Helper()
	return func() *GormStore {
		gs, closePool := setupTestStoreWithDialector(t, dialector())
		t.Cleanup(closePool)
		require.NoError(t, gs.AddIndexers(cache.Indexers{"mesh": meshIndex}))
		return gs
	}
}

func sqliteReplicas(t *testing.T) openReplica {
	path := tempSQLitePath(t) + "?_journal_mode=WAL&_busy_timeout=5000&_txlock=immediate"
	return replicas(t, func() gorm.Dialector { return sqlite.Open(path) })
}

func meshIndex(obj any) ([]string, error) {
	mesh := obj.(model.Resource).ResourceMesh()
	return []string{mesh, mesh}, nil
}

func mockRow(key, mesh string) *mockResource {
	return &mockResource{Kind: "TestResource", Key: key, Mesh: mesh}
}

func indexRow(key, mesh string) ResourceIndexModel {
	return ResourceIndexModel{ResourceKind: "TestResource", ResourceKey: key, IndexName: "mesh", IndexValue: mesh, Operator: "Equals"}
}

func storedRows(t *testing.T, gs *GormStore) []ResourceIndexModel {
	t.Helper()
	var rows []ResourceIndexModel
	require.NoError(t, gs.pool.GetDB().Where("resource_kind = ?", gs.kind.ToString()).Order("id").Find(&rows).Error)
	return rows
}

func resourceKeys(resources []model.Resource) []string {
	keys := make([]string, len(resources))
	for i, r := range resources {
		keys[i] = r.ResourceKey()
	}
	return keys
}

func TestGormStore_InitDoesNotInterruptIndexQueries(t *testing.T) {
	checkReadsDuringInit(t, sqliteReplicas(t))
}

func checkReadsDuringInit(t *testing.T, open openReplica) {
	a, b := open(), open()
	require.NoError(t, a.Init(nil))
	var want []string
	var list []interface{}
	for i := 0; i < 105; i++ {
		key := fmt.Sprintf("key-%03d", i)
		want = append(want, key)
		list = append(list, mockRow(key, "stable"))
	}
	require.NoError(t, a.Replace(list, ""))
	before := storedRows(t, a)
	require.Len(t, before, len(want))
	// Force a real repair on a different key while the reader uses the stable set.
	other, err := FromResource(mockRow("missing", "other"))
	require.NoError(t, err)
	require.NoError(t, a.pool.GetDB().Scopes(TableScope("TestResource")).Create(other).Error)

	paused, resume, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	var once sync.Once
	defer func() { once.Do(func() { close(resume) }) }()
	// Hold B inside its repair transaction while A performs complete queries.
	callbacks := b.pool.GetDB().Callback()
	require.NoError(t, callbacks.Create().After("gorm:create").Register("test:pause", func(tx *gorm.DB) {
		if tx.Statement.Table == "resource_indices" {
			close(paused)
			<-resume
		}
	}))
	require.NoError(t, callbacks.Delete().Before("gorm:delete").Register("test:no-bulk-delete", func(tx *gorm.DB) {
		tx.AddError(errors.New("repairing a missing index must not delete existing rows"))
	}))
	go func() { done <- b.Init(nil) }()
	select {
	case <-paused:
	case err := <-done:
		t.Fatalf("Init ended before repairing the missing index: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("Init did not reach the repair")
	}
	conditions := []index.IndexCondition{{IndexName: "mesh", Value: "stable", Operator: index.Equals}}
	for i := 0; ; i++ {
		keys, err := a.IndexKeys("mesh", "stable")
		require.NoError(t, err)
		require.ElementsMatch(t, want, keys)
		rows, err := a.ListByIndexes(conditions)
		require.NoError(t, err)
		require.Equal(t, want, resourceKeys(rows))
		page, err := a.PageListByIndexes(conditions, model.PageReq{PageOffset: 95, PageSize: 10})
		require.NoError(t, err)
		require.Equal(t, len(want), page.Total)
		require.Equal(t, want[95:], resourceKeys(page.Data))
		if i == 1 {
			once.Do(func() { close(resume) })
		}
		select {
		case err := <-done:
			require.NoError(t, err)
			after := storedRows(t, a)
			require.Len(t, after, len(want)+1)
			require.Equal(t, before, after[:len(before)])
			return
		default:
		}
	}
}

func TestGormStore_ConcurrentColdInit(t *testing.T) {
	checkColdInit(t, sqliteReplicas(t))
}

func checkColdInit(t *testing.T, open openReplica) {
	kind := model.ResourceKind(fmt.Sprintf("ColdStart%d", time.Now().UnixNano()))
	db := open().pool.GetDB()
	table := TableNameForKind(kind.ToString())
	require.False(t, db.Migrator().HasTable(table))
	defer func() { require.NoError(t, db.Migrator().DropTable(table)) }()
	concurrentInit(t, open, kind)
	require.True(t, db.Migrator().HasTable(table))
	require.True(t, db.Migrator().HasTable(&ResourceIndexModel{}))
}

func TestGormStore_ConcurrentInitIsIdempotent(t *testing.T) {
	checkConcurrentInit(t, sqliteReplicas(t))
}

func concurrentInit(t *testing.T, open openReplica, kind model.ResourceKind) {
	start := make(chan struct{})
	done := make(chan error, 3)
	for i := 0; i < cap(done); i++ {
		b := open()
		b.kind = kind
		go func() {
			<-start
			done <- b.Init(nil)
		}()
	}
	close(start)
	for i := 0; i < cap(done); i++ {
		assert.NoError(t, <-done)
	}
}

func checkConcurrentInit(t *testing.T, open openReplica) {
	a := open()
	require.NoError(t, a.Init(nil))
	require.NoError(t, a.Replace([]interface{}{mockRow("a", "current"), mockRow("b", "current")}, ""))
	db := a.pool.GetDB()
	require.NoError(t, db.Where("resource_kind = ? AND resource_key = ?", a.kind.ToString(), "b").Delete(&ResourceIndexModel{}).Error)
	unknown := indexRow("a", "keep")
	unknown.IndexName = "future"
	other := indexRow("gone", "other")
	other.ResourceKind = "OtherKind"
	dirty := []ResourceIndexModel{indexRow("a", "current"), indexRow("a", "old"), indexRow("gone", "orphan"), unknown, other}
	require.NoError(t, db.Create(&dirty).Error)
	concurrentInit(t, open, a.kind)
	before := storedRows(t, a)
	var got []ResourceIndexModel
	for _, row := range before {
		row.ID = 0
		got = append(got, row)
	}
	require.ElementsMatch(t, []ResourceIndexModel{indexRow("a", "current"), indexRow("b", "current"), unknown}, got)
	require.NoError(t, db.First(&ResourceIndexModel{}, dirty[4].ID).Error)
	require.NoError(t, db.Delete(&dirty[4]).Error)

	aligned := open()
	check := func(tx *gorm.DB) {
		if _, inTx := tx.Statement.ConnPool.(gorm.TxCommitter); inTx {
			tx.AddError(errors.New("aligned scan used a transaction"))
		}
	}
	callbacks := aligned.pool.GetDB().Callback()
	require.NoError(t, callbacks.Query().Before("gorm:query").Register("test:unlocked", check))
	require.NoError(t, callbacks.Delete().Before("gorm:delete").Register("test:no-delete", check))
	require.NoError(t, callbacks.Create().Before("gorm:create").Register("test:no-insert", check))
	require.NoError(t, aligned.Init(nil))
	require.Equal(t, before, storedRows(t, a))
}

func TestGormStore_BackfillPreservesConcurrentUpdate(t *testing.T) {
	checkConcurrentWrite(t, sqliteReplicas(t))
}

func checkConcurrentWrite(t *testing.T, open openReplica) {
	a, b := open(), open()
	require.NoError(t, a.Init(nil))
	require.NoError(t, a.Replace([]interface{}{mockRow("a", "old"), mockRow("b", "old")}, ""))
	db := a.pool.GetDB()
	stale := []ResourceIndexModel{indexRow("a", "stale"), indexRow("b", "stale")}
	require.NoError(t, db.Create(&stale).Error)
	var locks []string
	require.NoError(t, b.pool.GetDB().Callback().Query().After("gorm:query").Register("test:locks", func(tx *gorm.DB) {
		if _, locked := tx.Statement.Clauses["FOR"]; locked {
			locks = append(locks, tx.Statement.Table)
		}
	}))
	var once sync.Once
	b.indexers["mesh"] = func(obj any) ([]string, error) {
		// The unlocked scan has read both resources and their old indices.
		once.Do(func() {
			require.NoError(t, a.Update(mockRow("a", "new")))
			require.NoError(t, a.Delete(mockRow("b", "old")))
			require.NoError(t, a.Add(mockRow("c", "added")))
		})
		return meshIndex(obj)
	}
	require.NoError(t, b.Init(nil))
	rows := storedRows(t, a)
	require.Len(t, rows, 2)
	for i := range rows {
		rows[i].ID = 0
	}
	require.ElementsMatch(t, []ResourceIndexModel{indexRow("a", "new"), indexRow("c", "added")}, rows)
	table := TableNameForKind(a.kind.ToString())
	require.Equal(t, []string{table, "resource_indices", table}, locks)
}

func TestGormStore_OrphanRecheck(t *testing.T) {
	open := sqliteReplicas(t)
	a, b := open(), open()
	require.NoError(t, a.Init(nil))
	orphan := indexRow("again", "old")
	require.NoError(t, a.pool.GetDB().Create(&orphan).Error)
	var queries []string
	callbacks := b.pool.GetDB().Callback()
	require.NoError(t, callbacks.Query().After("gorm:query").Register("test:recreate", func(tx *gorm.DB) {
		if _, locked := tx.Statement.Clauses["FOR"]; locked {
			queries = append(queries, tx.Statement.Table)
		}
		if strings.Contains(tx.Statement.SQL.String(), "NOT EXISTS") && tx.RowsAffected > 0 {
			require.NoError(t, a.Add(mockRow("again", "new")))
		}
	}))
	require.NoError(t, b.Init(nil))
	require.Equal(t, []string{TableNameForKind("TestResource")}, queries)
	rows := storedRows(t, a)
	require.Len(t, rows, 1)
	require.NotEqual(t, orphan.ID, rows[0].ID)
	require.Equal(t, "new", rows[0].IndexValue)
}

func TestGormStore_IndexKeysKeyOnlyProjection(t *testing.T) {
	a := sqliteReplicas(t)()
	require.NoError(t, a.Init(nil))
	require.NoError(t, a.Add(mockRow("k", "match")))
	db := a.pool.GetDB()
	duplicate := indexRow("k", "match")
	require.NoError(t, db.Create(&duplicate).Error)
	require.NoError(t, db.Table(TableNameForKind(a.kind.ToString())).Where("resource_key = ?", "k").Update("data", "{").Error)
	var queries []string
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:projection", func(tx *gorm.DB) {
		queries = append(queries, tx.Statement.SQL.String())
	}))
	keys, err := a.IndexKeys("mesh", "match")
	require.NoError(t, err)
	require.Equal(t, []string{"k"}, keys)
	require.Len(t, queries, 1)
	require.Contains(t, queries[0], "SELECT DISTINCT `resource_key` FROM `resource_indices`")
	require.NoError(t, a.backfillIndices())
	require.Len(t, storedRows(t, a), 2)
}

func TestGormStore_BackfillMismatchedKey(t *testing.T) {
	a := sqliteReplicas(t)()
	require.NoError(t, a.Init(nil))
	require.NoError(t, a.Add(mockRow("first", "old")))
	require.NoError(t, a.Add(mockRow("second", "current")))
	before := storedRows(t, a)
	wrong, err := FromResource(mockRow("second", "wrong"))
	require.NoError(t, err)
	db := a.pool.GetDB().Table(TableNameForKind(a.kind.ToString()))
	require.NoError(t, db.Where("resource_key = ?", "first").Update("data", wrong.Data).Error)
	require.NoError(t, a.backfillIndices())
	require.Equal(t, before, storedRows(t, a))
}

func TestGormStore_BackfillEmptyIndex(t *testing.T) {
	open := sqliteReplicas(t)
	a, b := open(), open()
	require.NoError(t, a.Init(nil))
	require.NoError(t, a.Add(mockRow("first", "old")))
	b.indexers["mesh"] = func(any) ([]string, error) { return nil, nil }
	require.NoError(t, b.Init(nil))
	require.Empty(t, storedRows(t, a))
}

func TestGormStore_BackfillFailurePreservesIndices(t *testing.T) {
	open := sqliteReplicas(t)
	a, b := open(), open()
	require.NoError(t, a.Init(nil))
	require.NoError(t, a.Add(mockRow("key", "old")))
	before := storedRows(t, a)
	b.indexers["mesh"] = func(any) ([]string, error) { return nil, errors.New("invalid index") }
	require.NoError(t, b.Init(nil))
	require.Equal(t, before, storedRows(t, a))
	require.NoError(t, a.pool.GetDB().Exec("CREATE TRIGGER reject_index BEFORE INSERT ON resource_indices BEGIN SELECT RAISE(ABORT, 'fail'); END").Error)
	require.Error(t, a.Update(mockRow("key", "new")))
	require.Equal(t, before, storedRows(t, a))
	obj, exists, err := a.GetByKey("key")
	require.NoError(t, err)
	require.True(t, exists)
	require.Equal(t, "old", obj.(*mockResource).Mesh)
}

func TestGormStore_MixedVersionLegacyBackfill(t *testing.T) {
	checkLegacyBackfill(t, sqliteReplicas(t))
}

func checkLegacyBackfill(t *testing.T, open openReplica) {
	current, legacy := open(), open()
	require.NoError(t, current.Init(nil))
	require.NoError(t, current.Replace([]interface{}{mockRow("key", "old")}, ""))

	// Reproduce the two halves of the legacy Init around a committed new-version
	// write. The old replica reads its snapshot outside the rebuild transaction.
	db := legacy.pool.GetDB()
	var snapshot []ResourceModel
	require.NoError(t, db.Scopes(TableScope(legacy.kind.ToString())).Find(&snapshot).Error)
	require.Len(t, snapshot, 1)
	require.NoError(t, current.Update(mockRow("key", "new")))
	requireIndexKeys(t, current, "mesh", "new", "key")

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("resource_kind = ?", legacy.kind.ToString()).Delete(&ResourceIndexModel{}).Error; err != nil {
			return err
		}
		old := indexRow(snapshot[0].ResourceKey, snapshot[0].Mesh)
		return tx.Create(&old).Error
	}))
	requireIndexKeys(t, current, "mesh", "old", "key")
	requireIndexKeys(t, current, "mesh", "new")

	// Start a fresh target replica after the last legacy transaction commits.
	final := open()
	require.NoError(t, final.Init(nil))
	requireIndexKeys(t, current, "mesh", "old")
	requireIndexKeys(t, current, "mesh", "new", "key")
	require.Len(t, storedRows(t, final), 1)
}

func TestGormStore_MixedVersionIndexerSets(t *testing.T) {
	checkMixedIndexers(t, sqliteReplicas(t))
}

func checkMixedIndexers(t *testing.T, open openReplica) {
	old := open()
	require.NoError(t, old.Init(nil))
	first := mockRow("existing", "shared")
	first.Meta.Name = "before"
	require.NoError(t, old.Replace([]interface{}{first}, ""))

	startTarget := func() *GormStore {
		target := open()
		require.NoError(t, target.AddIndexers(cache.Indexers{
			"app": func(obj any) ([]string, error) {
				return []string{obj.(model.Resource).ResourceMeta().Name}, nil
			},
		}))
		require.NoError(t, target.Init(nil))
		return target
	}
	reader := startTarget()
	requireIndexKeys(t, reader, "app", "before", "existing")

	// Even a resource-first writer cannot compute an index it doesn't know.
	first.Meta.Name = "after"
	require.NoError(t, old.Update(first))
	added := mockRow("added", "shared")
	added.Meta.Name = "after"
	require.NoError(t, old.Add(added))
	requireIndexKeys(t, reader, "mesh", "shared", "existing", "added")
	requireIndexKeys(t, reader, "app", "before", "existing")
	requireIndexKeys(t, reader, "app", "after")

	startTarget()
	requireIndexKeys(t, reader, "app", "before")
	requireIndexKeys(t, reader, "app", "after", "existing", "added")
	requireIndexKeys(t, reader, "mesh", "shared", "existing", "added")
	require.Len(t, storedRows(t, reader), 4)
}

func requireIndexKeys(t *testing.T, gs *GormStore, name, value string, want ...string) {
	t.Helper()
	keys, err := gs.IndexKeys(name, value)
	require.NoError(t, err)
	require.ElementsMatch(t, want, keys)
}

func TestGormStore_StableOrderAndEscapedWildcards(t *testing.T) {
	checkQueries(t, sqliteReplicas(t))
}

func checkQueries(t *testing.T, open openReplica) {
	a := open()
	require.NoError(t, a.Init(nil))
	db := a.pool.GetDB()
	if db.Dialector.Name() == "sqlite" {
		a.pool.sqlDB.SetMaxOpenConns(1)
		require.NoError(t, db.Exec("PRAGMA reverse_unordered_selects=ON").Error)
	}
	want := []string{"B", "Z", "a", "c", "d", "z2"}
	values := []string{"app%service", "app_service", "app\\service", "app!service", "appXservice", "app%_\\!end"}
	var list []interface{}
	for _, i := range []int{3, 0, 2, 5, 1, 4} {
		list = append(list, mockRow(want[i], values[i]))
	}
	require.NoError(t, a.Replace(list, ""))
	rows, err := a.GetByKeys([]string{"z2", "a", "B", "absent", "a", "Z", "d", "c"})
	require.NoError(t, err)
	require.Equal(t, want, resourceKeys(rows))
	for prefix, keys := range map[string][]string{
		"": want, "app%": {"B", "z2"}, "app_": {"Z"}, "app\\": {"a"}, "app!": {"c"}, "app%_\\!": {"z2"},
	} {
		conditions := []index.IndexCondition{{IndexName: "mesh", Operator: index.HasPrefix, Value: prefix}}
		for repeat := 0; repeat < 3; repeat++ {
			var got []string
			for offset := 0; offset < len(keys); offset += 2 {
				page, err := a.PageListByIndexes(conditions, model.PageReq{PageOffset: offset, PageSize: 2})
				require.NoError(t, err)
				require.Equal(t, len(keys), page.Total, prefix)
				got = append(got, resourceKeys(page.Data)...)
			}
			require.Equal(t, keys, got, prefix)
		}
	}
	rows, err = a.ListByIndexes([]index.IndexCondition{
		{IndexName: "mesh", Operator: index.HasPrefix, Value: "app%"},
		{IndexName: "mesh", Operator: index.Equals, Value: values[0]},
	})
	require.NoError(t, err)
	require.Equal(t, []string{"B"}, resourceKeys(rows))
}

// Supply a dedicated disposable database. Each case replaces TestResource rows.
func TestGormStore_Integration(t *testing.T) {
	for _, driver := range []struct {
		name, env string
		open      func(string) gorm.Dialector
	}{
		{"mysql", "DUBBO_ADMIN_TEST_MYSQL_DSN", mysql.Open},
		{"postgres", "DUBBO_ADMIN_TEST_POSTGRES_DSN", postgres.Open},
	} {
		t.Run(driver.name, func(t *testing.T) {
			dsn := os.Getenv(driver.env)
			if dsn == "" {
				t.Skipf("set %s to run integration tests", driver.env)
			}
			for _, tc := range []struct {
				name  string
				check func(*testing.T, openReplica)
			}{
				{"ColdInit", checkColdInit},
				{"ReadsDuringInit", checkReadsDuringInit},
				{"ConcurrentInit", checkConcurrentInit},
				{"ConcurrentWrite", checkConcurrentWrite},
				{"MixedVersionLegacyBackfill", checkLegacyBackfill},
				{"MixedVersionIndexerSets", checkMixedIndexers},
				{"Queries", checkQueries},
			} {
				t.Run(tc.name, func(t *testing.T) {
					tc.check(t, replicas(t, func() gorm.Dialector { return driver.open(dsn) }))
				})
			}
		})
	}
}
