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

package dbcommon_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"

	"github.com/apache/dubbo-admin/pkg/config"
	storecfg "github.com/apache/dubbo-admin/pkg/config/store"
	"github.com/apache/dubbo-admin/pkg/core/store"
	"github.com/apache/dubbo-admin/pkg/store/dbcommon"
	_ "github.com/apache/dubbo-admin/pkg/store/mysql"
	_ "github.com/apache/dubbo-admin/pkg/store/postgres"
)

// Pre-open the shared pool with no explicit options so both real factory
// entry points can be exercised without requiring network services.
func TestStoreFactoryPoolConfig(t *testing.T) {
	for _, driver := range []string{storecfg.MySQL, storecfg.Postgres} {
		t.Run(driver, func(t *testing.T) {
			cfg := storecfg.DefaultStoreConfig()
			require.NoError(t, config.FromYAML([]byte("maxOpenConns: 17\nmaxIdleConns: 0\nconnMaxLifetime: 2h\nconnMaxIdleTime: 30s"), cfg))
			cfg.Type, cfg.Address = driver, t.Name()
			pool, err := dbcommon.GetOrCreatePool(sqlite.Open(":memory:"), driver, cfg.PoolKey(), nil)
			require.NoError(t, err)
			defer pool.Close()
			factory, err := store.FactoryRegistry().GetStoreFactory(driver)
			require.NoError(t, err)
			gs, err := factory.New("TestResource", cfg)
			require.NoError(t, err)
			defer pool.Close()
			require.Same(t, pool, gs.(*dbcommon.GormStore).Pool())
			require.Equal(t, 17, pool.Stats().MaxOpenConnections)
			require.NoError(t, pool.Ping())
			require.Zero(t, pool.Stats().Idle)
			same, err := dbcommon.GetOrCreatePool(nil, driver, cfg.PoolKey(), &dbcommon.ConnectionPoolConfig{
				MaxOpenConns: 17, MaxIdleConns: 0, ConnMaxLifetime: 2 * time.Hour, ConnMaxIdleTime: 30 * time.Second,
			})
			require.NoError(t, err)
			defer same.Close()
			require.Same(t, pool, same)
		})
	}
}
