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
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"k8s.io/client-go/tools/cache"

	"github.com/apache/dubbo-admin/pkg/core/discovery/subscriber"
	"github.com/apache/dubbo-admin/pkg/core/events"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store"
	"github.com/apache/dubbo-admin/pkg/core/store/index"
)

func postgresZKTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("DUBBO_ADMIN_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set DUBBO_ADMIN_TEST_POSTGRES_DSN for PostgreSQL integration tests")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	tx := db.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { tx.Rollback() })
	require.NoError(t, tx.Exec("CREATE SCHEMA dubbo_long_key_test").Error)
	require.NoError(t, tx.Exec("SET LOCAL search_path TO dubbo_long_key_test").Error)

	return tx
}

func TestPostgresZKMetadataRollback(t *testing.T) {
	tx := postgresZKTestDB(t)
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

type eventStoreRouter struct {
	store.Router
	events *GormStore
}

func (r eventStoreRouter) ResourceKindRoute(coremodel.ResourceKind) (store.ResourceStore, error) {
	return r.events, nil
}

func TestPostgresZKMetadataEventIndex(t *testing.T) {
	tx := postgresZKTestDB(t)
	openStore := func() *GormStore {
		t.Helper()
		events := NewGormStore(meshresource.LifecycleEventKind, "", &ConnectionPool{db: tx})
		require.NoError(t, events.Init(nil))
		return events
	}
	router := eventStoreRouter{events: openStore()}
	app := strings.Repeat("a", 220)
	service := strings.Repeat("订", 34)
	for _, suffix := range []string{"", "甲", "乙"} {
		subscriber.RecordRegistryEvent(router, subscriber.RegistryEventInput{
			Mesh: "test", SourceType: "zookeeper", Category: "metadata", Action: "added",
			AppName: app, ServiceName: service + suffix, Message: "added " + service + suffix,
		})
	}
	// On rollback the old store rebuilds the same varchar(255) index from the stored objects.
	for _, events := range []*GormStore{router.events, openStore()} {
		results, err := events.ListByIndexes([]index.IndexCondition{
			{IndexName: index.ByMeshIndex, Value: "test", Operator: index.Equals},
			{IndexName: index.ByLifecycleEventInvolvedObjName, Value: app + "/" + service, Operator: index.HasPrefix},
		})
		require.NoError(t, err)
		require.Len(t, results, 3)
	}
}

type discardServiceEvents struct{}

func (discardServiceEvents) Send(events.Event) {}

func TestPostgresZKServiceIdentity(t *testing.T) {
	// The service key includes the mesh. The metadata index omits the mesh
	// but includes both version and group.
	for _, tc := range []struct{ service, app int }{
		{239, 250}, {240, 251}, {244, 255}, {246, 256}, {260, 260},
	} {
		t.Run(fmt.Sprintf("service-%d-app-%d", tc.service, tc.app), func(t *testing.T) {
			tx := postgresZKTestDB(t)
			open := func(kind coremodel.ResourceKind) *GormStore {
				s := NewGormStore(kind, "", &ConnectionPool{db: tx})
				require.NoError(t, s.Init(nil))
				return s
			}
			providers := open(meshresource.ServiceProviderMetadataKind)
			consumers := open(meshresource.ServiceConsumerMetadataKind)
			services := open(meshresource.ServiceKind)
			apps := open(meshresource.ApplicationKind)
			sub := subscriber.NewServiceProviderMetadataEventSubscriber(apps, services, providers, discardServiceEvents{})
			const mesh = "test"
			app := strings.Repeat("应", tc.app)
			name := strings.Repeat("订", tc.service-1) + "A"
			key := meshresource.BuildServiceIdentityKey(name, "1.0", "retail")
			params := fmt.Sprintf(`{"interface":%q,"application":%q,"version":"1.0","group":"retail"}`, name, app)
			provider := meshresource.ToServiceProviderMetadataRes(mesh, fmt.Sprintf(`{"canonicalName":%q,"parameters":%s}`, name, params))
			consumer := meshresource.ToServiceConsumerMetadataByRawData(mesh, params)
			require.NoError(t, providers.Add(provider))
			require.NoError(t, sub.ProcessEvent(events.NewResourceChangedEvent(cache.Added, nil, provider)))
			require.NoError(t, consumers.Add(consumer))
			application, found, err := apps.GetByKey(meshresource.RegistryResourceKey(mesh, app))
			require.NoError(t, err)
			require.True(t, found)
			require.Equal(t, app, application.(*meshresource.ApplicationResource).Spec.Name)
			for _, kind := range []coremodel.ResourceKind{meshresource.ServiceProviderMetadataKind, meshresource.ServiceConsumerMetadataKind, meshresource.ServiceKind} {
				reopened := open(kind)
				// An old binary rebuilds indexes from the stored JSON on rollback.
				var row ResourceModel
				require.NoError(t, tx.Scopes(TableScope(kind.ToString())).First(&row).Error)
				newResource, err := coremodel.ResourceSchemaRegistry().NewResourceFunc(kind)
				require.NoError(t, err)
				legacy := newResource()
				require.NoError(t, json.Unmarshal(row.Data, legacy))
				for _, fn := range reopened.GetIndexers() {
					values, err := fn(legacy)
					require.NoError(t, err)
					for _, v := range values {
						require.LessOrEqual(t, utf8.RuneCountInString(v), 255)
					}
				}
				if kind == meshresource.ServiceKind {
					rows, err := reopened.ListByIndexes([]index.IndexCondition{{IndexName: index.ByServiceName, Operator: index.HasPrefix, Value: name}})
					require.NoError(t, err)
					require.Len(t, rows, 1)
					require.Equal(t, name, rows[0].(*meshresource.ServiceResource).Spec.Name)
					continue
				}
				idx, want := index.ByServiceProviderServiceKey, provider
				if kind == meshresource.ServiceConsumerMetadataKind {
					idx, want = index.ByServiceConsumerServiceKey, consumer
				}
				appIndex := index.ByServiceProviderAppName
				if kind == meshresource.ServiceConsumerMetadataKind {
					appIndex = index.ByServiceConsumerAppName
				}
				keys, err := reopened.IndexKeys(appIndex, app)
				require.NoError(t, err)
				require.Equal(t, []string{want.ResourceKey()}, keys)
				keys, err = reopened.IndexKeys(appIndex, app+"x")
				require.NoError(t, err)
				require.Empty(t, keys)
				rows, err := reopened.ByIndex(idx, key)
				require.NoError(t, err)
				require.Len(t, rows, 1)
				require.Equal(t, want.ResourceKey(), rows[0].(coremodel.Resource).ResourceKey())
				require.JSONEq(t, want.String(), rows[0].(coremodel.Resource).String())
				others, err := reopened.ByIndex(idx, key+"x")
				require.NoError(t, err)
				require.Empty(t, others)
			}
			require.NoError(t, sub.ProcessEvent(events.NewResourceChangedEvent(cache.Updated, provider, provider)))
			require.Len(t, services.List(), 1)
			require.NoError(t, providers.Delete(provider))
			require.NoError(t, sub.ProcessEvent(events.NewResourceChangedEvent(cache.Deleted, provider, nil)))
			require.Empty(t, services.List())
		})
	}
}

func TestPostgresInstanceIdentity(t *testing.T) {
	tx := postgresZKTestDB(t)
	open := func(k coremodel.ResourceKind) *GormStore {
		s := NewGormStore(k, "", &ConnectionPool{db: tx})
		require.NoError(t, s.Init(nil))
		return s
	}
	const mesh = "test"
	rpc, instances := open(meshresource.RPCInstanceKind), open(meshresource.InstanceKind)
	prefix := strings.Repeat("应", 255)
	apps := []string{strings.Repeat("应", 235), strings.Repeat("应", 236), prefix + "A", prefix + "B"}
	endpoint := func(app string) *meshresource.RPCInstanceResource {
		return meshresource.ToRPCInstance(mesh, app, "127.0.0.1", 20880, map[string]string{"dubbo.endpoints": "[]"})
	}
	for _, app := range apps {
		r := endpoint(app)
		require.NoError(t, rpc.Add(r))
		require.NoError(t, instances.Add(meshresource.FromRPCInstance(r)))
	}
	rpc, instances = open(meshresource.RPCInstanceKind), open(meshresource.InstanceKind)
	for _, app := range apps {
		r := endpoint(app)
		key := r.ResourceKey()
		require.LessOrEqual(t, utf8.RuneCountInString(key), 255)
		if app == apps[0] {
			require.Equal(t, mesh+"/"+app+"127.0.0.1:20880", key)
		}
		for _, tc := range []struct {
			s          *GormStore
			idx, value string
		}{
			{rpc, index.ByRPCInstanceAppName, app},
			{instances, index.ByInstanceAppNameIndex, app},
			{instances, index.ByInstanceNameIndex, r.Spec.Name},
		} {
			keys, err := tc.s.IndexKeys(tc.idx, tc.value)
			require.NoError(t, err)
			require.Equal(t, []string{key}, keys)
		}
		row, exists, err := instances.GetByKey(key)
		require.NoError(t, err)
		require.True(t, exists)
		spec := row.(*meshresource.InstanceResource).Spec
		require.Equal(t, app, spec.AppName)
		require.Equal(t, app+"127.0.0.1:20880", spec.Name)
		require.NoError(t, instances.Delete(meshresource.FromRPCInstance(r)))
		require.NoError(t, rpc.Delete(r))
	}
	require.Empty(t, rpc.ListKeys())
	require.Empty(t, instances.ListKeys())
}

func TestPostgresLongMeshInstance(t *testing.T) {
	tx := postgresZKTestDB(t)
	st := NewGormStore(meshresource.RPCInstanceKind, "", &ConnectionPool{db: tx})
	require.NoError(t, st.Init(nil))
	mesh := strings.Repeat("m", 188)
	app := strings.Repeat("a", 53)
	res := meshresource.ToRPCInstance(mesh, app, "127.0.0.1", 20880, map[string]string{"dubbo.endpoints": "[]"})
	require.NoError(t, st.Add(res))
	key := meshresource.RegistryResourceKey(mesh, res.Spec.Name)
	got, exists, err := st.GetByKey(key)
	require.NoError(t, err)
	require.True(t, exists)
	require.Equal(t, res.Spec.Name, got.(*meshresource.RPCInstanceResource).Spec.Name)
	require.NoError(t, st.Delete(res))
	require.Empty(t, st.ListKeys())
}
