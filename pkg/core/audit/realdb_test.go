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

package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/apache/dubbo-admin/pkg/config/app"
	auditcfg "github.com/apache/dubbo-admin/pkg/config/audit"
	"github.com/apache/dubbo-admin/pkg/core/runtime"
)

// Use an empty, disposable database. Never migrate or clean a pre-existing table.
func TestAuditRealDB(t *testing.T) {
	for _, dialect := range []string{"mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			dsn := os.Getenv("AUDIT_TEST_" + strings.ToUpper(dialect))
			if dsn == "" {
				t.Skip("requires an empty audit test database")
			}
			open := func() *gorm.DB {
				var driver gorm.Dialector = mysql.Open(dsn)
				if dialect == "postgres" {
					driver = postgres.Open(dsn)
				}
				db, err := gorm.Open(driver, &gorm.Config{})
				require.NoError(t, err)
				pool, err := db.DB()
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, pool.Close()) })
				return db
			}
			db := open()
			var name, zone, version string
			sql := "SELECT DATABASE(), @@session.time_zone, VERSION()"
			if dialect == "postgres" {
				sql = "SELECT current_database(),current_setting('TimeZone'),version()"
			}
			require.NoError(t, db.Raw(sql).Row().Scan(&name, &zone, &version))
			require.Equal(t, "audit_test", name)
			t.Logf("%s session zone %s", version, zone)
			require.False(t, db.Migrator().HasTable(&auditModel{}), "use an empty audit_test database")
			ctx := context.Background()
			start := make(chan struct{})
			errs := make(chan error, 6)
			for range cap(errs) {
				replica := open()
				go func() { <-start; errs <- migrate(ctx, replica) }()
			}
			close(start)
			for range cap(errs) {
				require.NoError(t, <-errs)
			}
			t.Cleanup(func() { require.NoError(t, db.Migrator().DropTable(&auditModel{})) })
			// Upgrade the original actor column with its composite index in place.
			alter := "ALTER TABLE operation_audit_logs MODIFY COLUMN actor VARCHAR(255)"
			if dialect == "postgres" {
				alter = "ALTER TABLE operation_audit_logs ALTER COLUMN actor TYPE VARCHAR(255)"
			}
			require.NoError(t, db.Exec(alter).Error)
			require.NoError(t, migrate(ctx, db))
			require.NoError(t, migrate(ctx, db))
			for _, idx := range []string{"idx_audit_time", "idx_audit_actor_time", "idx_audit_module_action_time", "idx_audit_mesh_time"} {
				require.True(t, db.Migrator().HasIndex(&auditModel{}, idx), idx)
			}
			t.Log("6 independent cold-start migrations, actor column upgrade, restart and four indexes OK")
			repo := NewGormRepository(db)
			repositoryContract(t, repo)
			// Exercise the cleanup job with a real retention cutoff, not just its SQL helpers.
			cfg := auditcfg.Default()
			cfg.RetentionDays = 1
			cfg.CleanupBatchSize = 2
			svc := NewService(repo, *cfg)
			defer svc.Close(ctx)
			now := time.Date(2026, 5, 2, 4, 0, 0, 133000000, time.UTC)
			for i := range 5 {
				require.NoError(t, repo.Append(ctx, testEvent(uuid.NewString(), now.Add(-25*time.Hour+time.Duration(i)*time.Second))))
			}
			require.NoError(t, repo.Append(ctx, testEvent(uuid.NewString(), now.Add(-24*time.Hour))))
			more, err := svc.cleanup(ctx, now)
			require.NoError(t, err)
			require.False(t, more)
			page, err := svc.List(ctx, AuditQuery{})
			require.NoError(t, err)
			require.Equal(t, int64(1), page.Total)
			require.Equal(t, now.Add(-24*time.Hour), page.List[0].OccurredAt)
			t.Log("retentionDays=1 cleanup of seven expired rows in batches of two, exact cutoff retained")
			broken := open()
			pool, err := broken.DB()
			require.NoError(t, err)
			require.NoError(t, pool.Close())
			writer := NewService(NewGormRepository(broken), *cfg)
			require.NoError(t, writer.Record(ctx, testEvent("", now)))
			require.NoError(t, writer.Flush(ctx))
			require.Equal(t, uint64(1), writer.failed.Load())
			require.NoError(t, writer.Close(ctx))
			t.Log("closed DB: failed write observed after Flush")
			testMigrationFailure(t, broken)

			if os.Getenv("AUDIT_TEST_EXPLAIN") == "1" {
				explainAudit(t, db)
			}
		})
	}
}

func explainAudit(t *testing.T, db *gorm.DB) {
	// Include the row retained by the cleanup test.
	var existing int64
	require.NoError(t, db.Model(&auditModel{}).Count(&existing).Error)
	const total = 100000
	base := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := int(existing); i < total; {
		rows := make([]auditModel, 0, 500)
		for i < total && len(rows) < cap(rows) {
			e := testEvent(uuid.NewString(), base.Add(time.Duration(i)*time.Second))
			e.Actor = fmt.Sprintf("local:user-%d", i%101)
			e.Mesh = fmt.Sprintf("mesh-%d", i%11)
			e.ResourceName = "demo.condition-router"
			rows = append(rows, toModel(e))
			i++
		}
		require.NoError(t, db.Create(&rows).Error)
	}
	var count int64
	require.NoError(t, db.Model(&auditModel{}).Count(&count).Error)
	require.Equal(t, int64(total), count)
	analyze := "ANALYZE operation_audit_logs"
	if db.Dialector.Name() == "mysql" {
		analyze = "ANALYZE TABLE operation_audit_logs"
	}
	require.NoError(t, db.Exec(analyze).Error)
	t.Logf("EXPLAIN rows=%d", count)
	end := base.Add(200000 * time.Second)
	for _, q := range []AuditQuery{
		{}, {Mesh: "mesh-3"}, {Actor: "local:user-7"},
		{Actor: "local:user-7", Module: "traffic", Action: "update", Mesh: "mesh-3", Status: StatusSuccess, StartTime: &base, EndTime: &end},
	} {
		sql := db.ToSQL(func(tx *gorm.DB) *gorm.DB {
			return applyFilters(tx.Model(&auditModel{}), q).Select(summaryColumns).Order("occurred_at DESC, id DESC").Limit(15).Find(&[]auditModel{})
		})
		explain(t, db, sql)
	}
	explain(t, db, "SELECT id FROM operation_audit_logs WHERE occurred_at < 1735690200000 ORDER BY occurred_at ASC, id ASC LIMIT 500")

	// With the default 500-row batches, 18,000 excess rows need two passes.
	cfg := auditcfg.Default()
	cfg.MaxRecords = total - 18000
	svc := NewService(NewGormRepository(db), *cfg)
	defer svc.Close(context.Background())
	for i, want := range []int64{90000, 82000} {
		more, err := svc.cleanup(context.Background(), end)
		require.NoError(t, err)
		require.Equal(t, i == 0, more)
		require.NoError(t, db.Model(&auditModel{}).Count(&count).Error)
		require.Equal(t, want, count)
	}
	t.Log("capacity backlog cleared in two passes: 100000 -> 90000 -> 82000")
}

func explain(t *testing.T, db *gorm.DB, sql string) {
	t.Helper()
	sql = "EXPLAIN " + sql
	var plan []map[string]any
	require.NoError(t, db.Raw(sql).Scan(&plan).Error)
	require.NotEmpty(t, plan)
	data, err := json.Marshal(plan)
	require.NoError(t, err)
	t.Logf("%s\n%s", sql, data)
}

type testDBSource struct {
	runtime.Component
	db       *gorm.DB
	releases int
}

func (*testDBSource) Type() runtime.ComponentType { return runtime.ResourceStore }
func (s *testDBSource) AcquireDB() (*gorm.DB, func() error, bool) {
	return s.db, func() error { s.releases++; return nil }, true
}

func testMigrationFailure(t *testing.T, db *gorm.DB) {
	t.Helper()
	source := &testDBSource{db: db}
	cfg := app.DefaultAdminConfig()
	cfg.Store.Type = db.Dialector.Name()
	builder, err := runtime.BuilderFor(context.Background(), cfg)
	require.NoError(t, err)
	require.NoError(t, builder.ActivateComponent(source))
	c := &component{}
	require.NoError(t, c.Init(builder))
	require.Nil(t, c.AuditService())
	require.Equal(t, 1, source.releases)
	require.NoError(t, c.Start(nil, nil))
	c.WaitForDone()
	t.Log("migration failure: startup continues, service unavailable, DB reference released once")
}
