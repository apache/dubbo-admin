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

package repository

import (
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	storecfg "github.com/apache/dubbo-admin/pkg/config/store"
	"github.com/apache/dubbo-admin/pkg/core/manager"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store"
	"github.com/apache/dubbo-admin/pkg/store/dbcommon"
)

func TestPostgresMCPMutationsAcrossReplicas(t *testing.T) {
	dsn := os.Getenv("DUBBO_ADMIN_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set DUBBO_ADMIN_TEST_POSTGRES_DSN to a disposable PostgreSQL database")
	}
	poolA, serversA, credentialsA := postgresMCPReplica(t, dsn)
	poolB, serversB, credentialsB := postgresMCPReplica(t, dsn)
	mesh := "mcp-" + uuid.NewString()
	checkRecreatedServer(t, mesh, serversA, serversB, credentialsB)
	const serverID = "orders"
	server, err := serversA.Create(mesh, serverID, &meshproto.MCPServerSnapshot{Description: "Orders"})
	require.NoError(t, err)
	t.Cleanup(func() {
		if current, err := GetServer(serversA.resources, mesh, serverID); err == nil {
			require.NoError(t, serversA.Delete(mesh, serverID, current.ResourceVersion))
		}
	})

	start := make(chan struct{})
	published := make(chan error, 2)
	for _, servers := range []*Servers{serversA, serversB} {
		go func() {
			<-start
			_, err := servers.Publish(mesh, serverID, server.ResourceVersion, func(*meshproto.MCPServerSnapshot) error { return nil })
			published <- err
		}()
	}
	close(start)
	first, second := <-published, <-published
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorIs(t, second, store.ErrorResourceConflict("", "", ""))
	current, err := GetServer(serversB.resources, mesh, serverID)
	require.NoError(t, err)
	require.Equal(t, int64(1), current.Spec.Published.Revision)

	credential, token, err := credentialsA.Create(mesh, serverID, "agent", time.Time{})
	require.NoError(t, err)
	_, secret, ok := strings.Cut(token, ".")
	require.True(t, ok)
	_, err = credentialsB.Authenticate(mesh, serverID, credential.Name, secret, time.Now())
	require.NoError(t, err)
	_, err = credentialsA.Revoke(mesh, serverID, credential.Name, credential.ResourceVersion)
	require.NoError(t, err)
	_, err = credentialsB.Authenticate(mesh, serverID, credential.Name, secret, time.Now())
	require.ErrorContains(t, err, "invalid MCP credential")

	// Pin the deleting replica to one session whose default snapshot is
	// taken before its parent lock can be acquired.
	deleter, err := poolB.GetDB().DB()
	require.NoError(t, err)
	deleter.SetMaxOpenConns(1)
	require.NoError(t, poolB.GetDB().Exec("SET default_transaction_isolation = 'repeatable read'").Error)

	// Pause a credential insert after the transaction has locked its parent.
	// A delete on another connection must wait for it and cascade to the
	// committed credential. PostgreSQL itself reports the blocking relation.
	locked := make(chan int, 1)
	release := make(chan struct{})
	gate := release
	require.NoError(t, poolA.GetDB().Callback().Create().Before("gorm:create").Register("test:hold_credential_insert", func(tx *gorm.DB) {
		if tx.Statement.Table != dbcommon.TableNameForKind(meshresource.MCPCredentialKind.ToString()) {
			return
		}
		var pid int
		err := tx.Statement.ConnPool.QueryRowContext(tx.Statement.Context, "SELECT pg_backend_pid()").Scan(&pid)
		if err != nil {
			_ = tx.AddError(err)
			return
		}
		locked <- pid
		<-gate
	}))
	var concurrent sync.WaitGroup
	defer func() {
		if release != nil {
			close(release)
		}
		concurrent.Wait()
		_ = poolA.GetDB().Callback().Create().Remove("test:hold_credential_insert")
	}()
	var issued *meshresource.MCPCredentialResource
	var issuedToken string
	created := make(chan error, 1)
	concurrent.Add(1)
	go func() {
		defer concurrent.Done()
		var err error
		issued, issuedToken, err = credentialsA.Create(mesh, serverID, "concurrent", time.Time{})
		created <- err
	}()
	var pid int
	select {
	case pid = <-locked:
	case err := <-created:
		t.Fatalf("credential insert finished before acquiring the parent lock: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("credential insert did not reach the parent lock")
	}
	deleted := make(chan error, 1)
	concurrent.Add(1)
	go func() {
		defer concurrent.Done()
		deleted <- serversB.Delete(mesh, serverID, current.ResourceVersion)
	}()
	require.Eventually(t, func() bool {
		var waiting bool
		err := poolA.GetDB().Raw("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid)))", pid).Scan(&waiting).Error
		return err == nil && waiting
	}, 5*time.Second, 10*time.Millisecond, "server delete must wait for the credential transaction")
	close(release)
	release = nil
	require.NoError(t, <-created)
	require.NoError(t, <-deleted)
	replacement, err := serversA.Create(mesh, serverID, &meshproto.MCPServerSnapshot{Description: "Replacement"})
	require.NoError(t, err)
	require.NotEqual(t, current.UID, replacement.UID)
	_, secret, ok = strings.Cut(issuedToken, ".")
	require.True(t, ok)
	_, err = credentialsB.Authenticate(mesh, serverID, issued.Name, secret, time.Now())
	require.ErrorIs(t, err, ErrInvalidCredential)
	remaining, err := credentialsB.List(mesh, serverID)
	require.NoError(t, err)
	require.Empty(t, remaining)
}

func postgresMCPReplica(t *testing.T, dsn string) (*dbcommon.ConnectionPool, *Servers, *Credentials) {
	t.Helper()
	pool, err := dbcommon.NewConnectionPool(postgres.Open(dsn), storecfg.Postgres, t.Name(), dbcommon.DefaultConnectionPoolConfig())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	stores := make(map[coremodel.ResourceKind]store.ResourceStore)
	for _, kind := range []coremodel.ResourceKind{meshresource.MCPServerKind, meshresource.MCPCredentialKind} {
		resourceStore := dbcommon.NewGormStore(kind, t.Name(), pool)
		require.NoError(t, resourceStore.Init(nil))
		stores[kind] = resourceStore
	}
	resources := manager.NewResourceManager(credentialTestRouter{stores: stores}, nil)
	servers, err := NewServers(resources)
	require.NoError(t, err)
	credentials, err := NewCredentials(resources)
	require.NoError(t, err)
	return pool, servers, credentials
}
