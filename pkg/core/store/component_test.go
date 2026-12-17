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

package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	storecfg "github.com/apache/dubbo-admin/pkg/config/store"
	"github.com/apache/dubbo-admin/pkg/core/runtime"
)

type healthStore struct{ ManagedResourceStore }

func (healthStore) Start(runtime.Runtime, <-chan struct{}) error { return nil }

func TestMemoryHealthLifecycle(t *testing.T) {
	sc := newStoreComponent()
	sc.storeType = storecfg.Memory
	sc.stores["test"] = healthStore{}
	stop := make(chan struct{})
	ctx := context.Background()
	require.Error(t, sc.CheckHealth(ctx))
	require.NoError(t, sc.Start(nil, stop))
	require.NoError(t, sc.CheckHealth(ctx))
	close(stop)
	require.Error(t, sc.CheckHealth(ctx))
}

type pingConnector struct {
	driver.Connector
	conn *pingConn
}

func (c pingConnector) Connect(context.Context) (driver.Conn, error) { return c.conn, nil }

type pingConn struct {
	driver.Conn
	calls int
	block bool
}

func (c *pingConn) Close() error { return nil }

func (c *pingConn) Ping(ctx context.Context) error {
	c.calls++
	if c.block {
		<-ctx.Done()
	}
	return ctx.Err()
}

func TestDatabaseHealth(t *testing.T) {
	for _, typ := range []storecfg.Type{storecfg.MySQL, storecfg.Postgres} {
		t.Run(typ, func(t *testing.T) {
			sc := newStoreComponent()
			sc.storeType = typ
			sc.stores["one"] = healthStore{}
			sc.stores["two"] = healthStore{}
			require.NoError(t, sc.Start(nil, nil))
			ctx := context.Background()
			require.Error(t, sc.CheckHealth(ctx))

			conn := &pingConn{}
			sc.sqlDB = sql.OpenDB(pingConnector{conn: conn})
			require.NoError(t, sc.CheckHealth(ctx))
			require.Equal(t, 1, conn.calls)

			conn.block = true
			short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
			defer cancel()
			require.ErrorIs(t, sc.CheckHealth(short), context.DeadlineExceeded)
			conn.block = false
			require.NoError(t, sc.CheckHealth(ctx))
			require.NoError(t, sc.sqlDB.Close())
			require.Error(t, sc.CheckHealth(ctx))
		})
	}
}
