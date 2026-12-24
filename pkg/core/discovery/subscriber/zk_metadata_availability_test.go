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

package subscriber

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/client-go/tools/cache"

	"github.com/apache/dubbo-admin/pkg/core/events"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store"
	"github.com/apache/dubbo-admin/pkg/store/memory"
)

type zkMetadataStoreRouter map[coremodel.ResourceKind]store.ResourceStore

func newZKMetadataStoreRouter(t *testing.T, kinds ...coremodel.ResourceKind) zkMetadataStoreRouter {
	t.Helper()
	router := make(zkMetadataStoreRouter, len(kinds))
	for _, kind := range kinds {
		st := memory.NewMemoryResourceStore(kind)
		require.NoError(t, st.Init(nil))
		router[kind] = st
	}
	return router
}

func (r zkMetadataStoreRouter) ResourceRoute(resource coremodel.Resource) (store.ResourceStore, error) {
	return r.ResourceKindRoute(resource.ResourceKind())
}

func (r zkMetadataStoreRouter) ResourceKindRoute(kind coremodel.ResourceKind) (store.ResourceStore, error) {
	st, ok := r[kind]
	if !ok {
		return nil, fmt.Errorf("unexpected kind %s", kind)
	}
	return st, nil
}

type zkMetadataEmitter struct {
	events []events.Event
}

func (e *zkMetadataEmitter) Send(event events.Event) {
	e.events = append(e.events, event)
}

func TestZKApplicationRevisionNormalizesAndRemovesMetadata(t *testing.T) {
	router := newZKMetadataStoreRouter(t, meshresource.RPCInstanceMetadataKind, meshresource.ZKMetadataKind)
	st := router[meshresource.RPCInstanceMetadataKind]
	subscriber := NewZKMetadataEventSubscriber(&zkMetadataEmitter{}, router)
	subscriber.CollectAvailability = true
	for _, path := range []string{"/dubbo/metadata/orders/rev-2", "/dubbo/orders/rev-2"} {
		resource := meshresource.ToZKMetadataResource("mesh-1", path,
			`{"services":{"/com.example.OrderService::tri":{"port":50051}}}`)
		require.NoError(t, subscriber.ProcessEvent(events.NewResourceChangedEvent(cache.Added, nil, resource)))
		raw, exists, err := st.GetByKey(coremodel.BuildResourceKey("mesh-1", "orders@rev-2"))
		require.NoError(t, err)
		require.True(t, exists)
		normalized := raw.(*meshresource.RPCInstanceMetadataResource)
		require.Equal(t, "tri", normalized.Spec.Services["/com.example.OrderService::tri"].Protocol)

		require.NoError(t, subscriber.ProcessEvent(events.NewResourceChangedEvent(cache.Deleted, resource, nil)))
		_, exists, err = st.GetByKey(normalized.ResourceKey())
		require.NoError(t, err)
		require.False(t, exists)
	}
}

func TestZKProviderReplacementKeepsNewRegistration(t *testing.T) {
	const endpoint = "tri://10.0.0.1:50051/demo.UserService?application=users&group=retail&version=1"
	node := func(params string) *meshresource.ZKMetadataResource {
		return meshresource.ToZKMetadataResource("demo", "/dubbo/demo.UserService/providers/"+url.PathEscape(endpoint+params), "")
	}
	old, current := node(""), node("&weight=100")
	for _, addFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("addFirst=%t", addFirst), func(t *testing.T) {
			router := newZKMetadataStoreRouter(t, meshresource.RPCInstanceMetadataKind)
			st := router[meshresource.RPCInstanceMetadataKind]
			sub := NewZKMetadataEventSubscriber(&zkMetadataEmitter{}, router)
			sub.CollectAvailability = true
			require.NoError(t, sub.ProcessEvent(events.NewResourceChangedEvent(cache.Added, nil, old)))
			add := events.NewResourceChangedEvent(cache.Added, nil, current)
			remove := events.NewResourceChangedEvent(cache.Deleted, old, nil)
			if addFirst {
				require.NoError(t, sub.ProcessEvent(add))
				require.NoError(t, sub.ProcessEvent(remove))
			} else {
				require.NoError(t, sub.ProcessEvent(remove))
				require.NoError(t, sub.ProcessEvent(add))
			}
			require.Len(t, st.List(), 1)
			require.True(t, st.List()[0].(*meshresource.RPCInstanceMetadataResource).Spec.GetAvailable())
			require.NoError(t, sub.ProcessEvent(events.NewResourceChangedEvent(cache.Deleted, current, nil)))
			require.Empty(t, st.List())
		})
	}
}

func TestZKMetadataDirectoriesDoNotFailDiscovery(t *testing.T) {
	emitter := &zkMetadataEmitter{}
	subscriber := NewZKMetadataEventSubscriber(emitter, zkMetadataStoreRouter{})
	subscriber.CollectAvailability = true
	for _, tt := range []struct {
		path string
		data string
	}{
		{"/dubbo/metadata/com.example.OrderService/provider", "127.0.0.1"},
		{"/dubbo/metadata/com.example.OrderService/consumer", `{"app":"directory"}`},
		{"/dubbo/metadata/com.example.OrderService/v2", "127.0.0.1"},
		{"/dubbo/metadata/com.example.OrderService/payments", "127.0.0.1"},
		{"/dubbo/metadata/com.example.OrderService/v2/payments/provider", ""},
	} {
		resource := meshresource.ToZKMetadataResource("mesh-1", tt.path, tt.data)
		require.NoError(t, subscriber.ProcessEvent(events.NewResourceChangedEvent(cache.Added, nil, resource)), tt.path)
	}
	require.Empty(t, emitter.events)
}

func TestZKProviderDefinitionDeletionIsScopedToMesh(t *testing.T) {
	router := newZKMetadataStoreRouter(t, meshresource.ServiceProviderMetadataKind, meshresource.LifecycleEventKind)
	st := router[meshresource.ServiceProviderMetadataKind]
	emitter := &zkMetadataEmitter{}
	subscriber := NewZKMetadataEventSubscriber(emitter, router)
	const path = "/dubbo/metadata/com.example.OrderService/payments/provider/orders"
	const data = `{"canonicalName":"com.example.OrderService","parameters":{"application":"orders","group":"payments"}}`
	mesh1 := meshresource.ToZKMetadataResource("mesh-1", path, data)
	mesh2 := meshresource.ToZKMetadataResource("mesh-2", path, data)

	require.NoError(t, subscriber.ProcessEvent(events.NewResourceChangedEvent(cache.Added, nil, mesh1)))
	require.NoError(t, subscriber.ProcessEvent(events.NewResourceChangedEvent(cache.Added, nil, mesh2)))
	require.Len(t, st.List(), 2)

	require.NoError(t, subscriber.ProcessEvent(events.NewResourceChangedEvent(cache.Deleted, mesh1, nil)))
	require.Len(t, st.List(), 1)
	require.Equal(t, "mesh-2", st.List()[0].(coremodel.Resource).ResourceMesh())
	require.Len(t, emitter.events, 3)
	deleted := emitter.events[2]
	require.Equal(t, cache.Deleted, deleted.Type())
	require.Equal(t, "mesh-1", deleted.OldObj().ResourceMesh())
	require.Equal(t, coremodel.BuildResourceKey("mesh-1", "com.example.OrderService::payments:orders"), deleted.OldObj().ResourceKey())
	require.Nil(t, deleted.NewObj())

	require.NoError(t, subscriber.ProcessEvent(events.NewResourceChangedEvent(cache.Deleted, mesh1, nil)))
	require.Len(t, emitter.events, 3)

	// A cleared definition also invalidates the old normalized resource.
	empty := meshresource.ToZKMetadataResource("mesh-2", path, "")
	require.NoError(t, subscriber.ProcessEvent(events.NewResourceChangedEvent(cache.Updated, mesh2, empty)))
	require.Empty(t, st.List())
	require.Len(t, emitter.events, 4)
	require.Equal(t, cache.Deleted, emitter.events[3].Type())
}

func TestZKMalformedProviderReplacementRetiresPreviousDefinition(t *testing.T) {
	for _, invalidData := range []string{`{"canonicalName":`, `{}`} {
		t.Run(invalidData, func(t *testing.T) {
			router := newZKMetadataStoreRouter(t, meshresource.ServiceProviderMetadataKind, meshresource.LifecycleEventKind)
			st := router[meshresource.ServiceProviderMetadataKind]
			emitter := &zkMetadataEmitter{}
			subscriber := NewZKMetadataEventSubscriber(emitter, router)
			const path = "/dubbo/metadata/com.example.OrderService/provider/orders"
			const data = `{"canonicalName":"com.example.OrderService","parameters":{"application":"orders"}}`
			current := meshresource.ToZKMetadataResource("mesh-1", path, data)
			otherMesh := meshresource.ToZKMetadataResource("mesh-2", path, data)
			bad := meshresource.ToZKMetadataResource(current.Mesh, path, invalidData)

			require.NoError(t, subscriber.ProcessEvent(events.NewResourceChangedEvent(cache.Added, nil, current)))
			require.NoError(t, subscriber.ProcessEvent(events.NewResourceChangedEvent(cache.Added, nil, otherMesh)))
			require.Error(t, subscriber.ProcessEvent(events.NewResourceChangedEvent(cache.Updated, current, bad)))
			require.NoError(t, subscriber.ProcessEvent(events.NewResourceChangedEvent(cache.Deleted, bad, nil)))

			require.Len(t, st.List(), 1)
			require.Equal(t, otherMesh.Mesh, st.List()[0].(coremodel.Resource).ResourceMesh())
			require.Len(t, emitter.events, 3)
			require.Equal(t, cache.Deleted, emitter.events[2].Type())
			require.Equal(t, current.Mesh, emitter.events[2].OldObj().ResourceMesh())
		})
	}
}

func TestZKProviderReplacementReconcilesChangedNormalizedKey(t *testing.T) {
	router := newZKMetadataStoreRouter(t, meshresource.ServiceProviderMetadataKind, meshresource.LifecycleEventKind)
	st := router[meshresource.ServiceProviderMetadataKind]
	subscriber := NewZKMetadataEventSubscriber(&zkMetadataEmitter{}, router)
	const path = "/dubbo/metadata/com.example.OrderService/provider/orders"
	current := meshresource.ToZKMetadataResource("mesh-1", path,
		`{"canonicalName":"com.example.OrderService","parameters":{"application":"orders"}}`)
	updated := meshresource.ToZKMetadataResource(current.Mesh, path,
		`{"canonicalName":"com.example.OrderService","parameters":{"application":"orders","group":"payments"}}`)
	require.NoError(t, subscriber.ProcessEvent(events.NewResourceChangedEvent(cache.Added, nil, current)))
	require.NoError(t, subscriber.ProcessEvent(events.NewResourceChangedEvent(cache.Updated, current, updated)))
	require.Len(t, st.List(), 1)
	require.Equal(t, "payments", st.List()[0].(*meshresource.ServiceProviderMetadataResource).Spec.Group)
}

func TestZKJavaRevisionTakesPrecedenceOverGo(t *testing.T) {
	for _, app := range []string{"orders", strings.Repeat("orders", 43)} {
		t.Run(fmt.Sprintf("length_%d", len(app)), func(t *testing.T) {
			router := newZKMetadataStoreRouter(t, meshresource.RPCInstanceMetadataKind, meshresource.ZKMetadataKind)
			sub := NewZKMetadataEventSubscriber(&zkMetadataEmitter{}, router)
			sub.CollectAvailability = true
			raw := router[meshresource.ZKMetadataKind]
			java := meshresource.ToZKMetadataResource("mesh", "/dubbo/metadata/"+app+"/r1", `{"services":{"demo.Orders:tri":{}}}`)
			goNode := meshresource.ToZKMetadataResource("mesh", "/dubbo/"+app+"/r1", `{"services":{"demo.Orders:dubbo":{}}}`)
			check := func(proto string) {
				all := router[meshresource.RPCInstanceMetadataKind].List()
				require.Len(t, all, 1)
				metadata := all[0].(*meshresource.RPCInstanceMetadataResource)
				require.Contains(t, metadata.Spec.Services, "demo.Orders:"+proto)
				require.Equal(t, app, metadata.Spec.App)
				require.Equal(t, app+"@r1", metadata.Name)
				require.LessOrEqual(t, len(metadata.ResourceKey()), 255)
			}
			for _, node := range []*meshresource.ZKMetadataResource{java, goNode} {
				require.NoError(t, raw.Add(node))
				require.NoError(t, sub.ProcessEvent(events.NewResourceChangedEvent(cache.Added, nil, node)))
				check("tri")
			}
			// Invocation only falls back on ErrNoNode, never on an empty Java value.
			empty := meshresource.ToZKMetadataResource("mesh", java.Spec.NodePath, "")
			require.NoError(t, raw.Update(empty))
			require.NoError(t, sub.ProcessEvent(events.NewResourceChangedEvent(cache.Updated, java, empty)))
			require.Empty(t, router[meshresource.RPCInstanceMetadataKind].List())
			require.NoError(t, raw.Delete(empty))
			require.NoError(t, sub.ProcessEvent(events.NewResourceChangedEvent(cache.Deleted, empty, nil)))
			check("dubbo")
			require.NoError(t, raw.Delete(goNode))
			require.NoError(t, sub.ProcessEvent(events.NewResourceChangedEvent(cache.Deleted, goNode, nil)))
			require.Empty(t, router[meshresource.RPCInstanceMetadataKind].List())
		})
	}
}
