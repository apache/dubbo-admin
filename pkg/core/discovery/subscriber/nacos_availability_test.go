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
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/client-go/tools/cache"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/common/constants"
	"github.com/apache/dubbo-admin/pkg/core/events"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/core/store"
)

func TestNacosInterfaceRegistrationNormalizesHealthAndProtocol(t *testing.T) {
	service := meshresource.NewNacosServiceResourceWithAttributes("providers:com.example.OrderService:v1:", "mesh-1")
	service.Spec.Instances = []*meshproto.NacosInstance{{
		Ip: "127.0.0.1", Port: 20880, Healthy: true, Enabled: true, Weight: 1,
		Metadata: map[string]string{
			constants.Application:  "orders",
			constants.InterfaceKey: "com.example.OrderService",
			constants.ProtocolKey:  "dubbo",
			constants.URLParamsKey: `{"protocol":"tri"}`,
		},
	}}
	resources, err := nacosInterfaceExports(service)
	require.NoError(t, err)
	require.Len(t, resources, 1)
	for _, res := range resources {
		require.Equal(t, "orders", res.Spec.App)
		require.NotEmpty(t, res.Spec.InstanceName)
		require.True(t, *res.Spec.Available)
		export := res.Spec.Services["com.example.OrderService:v1:"]
		require.Equal(t, "dubbo", export.Protocol)
		require.Equal(t, "v1", export.Version)
	}
	service.Spec.Instances[0].Healthy = false
	resources, err = nacosInterfaceExports(service)
	require.NoError(t, err)
	for _, res := range resources {
		require.False(t, *res.Spec.Available)
	}
}

func TestNacosInterfaceRegistrationWithoutApplicationStillHasEvidence(t *testing.T) {
	service := meshresource.NewNacosServiceResourceWithAttributes("providers:com.example.OrderService::", "mesh-1")
	service.Spec.Instances = []*meshproto.NacosInstance{{
		Ip: "127.0.0.1", Port: 20880, Healthy: true, Enabled: true, Weight: 1,
		Metadata: map[string]string{"path": "/com.example.OrderService", constants.ProtocolKey: "tri"},
	}}
	resources, err := nacosInterfaceExports(service)
	require.NoError(t, err)
	require.Len(t, resources, 1)
	for _, res := range resources {
		require.Empty(t, res.Spec.App)
		require.NotEmpty(t, res.Spec.InstanceName)
		require.True(t, *res.Spec.Available)
		require.Equal(t, "tri", res.Spec.Services["com.example.OrderService::"].Protocol)
	}
}

func TestNacosInterfaceRegistrationRequiresBusinessEndpoint(t *testing.T) {
	service := meshresource.NewNacosServiceResourceWithAttributes("providers:demo.Orders::", "mesh")
	for _, metadata := range []map[string]string{
		{constants.InterfaceKey: "demo.Orders", constants.URLParamsKey: `{"protocol":"tri"}`},
		{constants.ProtocolKey: "dubbo"},
	} {
		service.Spec.Instances = []*meshproto.NacosInstance{{
			Ip: "127.0.0.1", Port: 20880, Healthy: true, Enabled: true, Weight: 1, Metadata: metadata,
		}}
		resources, err := nacosInterfaceExports(service)
		require.NoError(t, err)
		require.Empty(t, resources)
	}
}

type failedInstanceStore struct{ store.ResourceStore }

func (failedInstanceStore) Add(any) error { return errors.New("instance write failed") }

func TestNacosFailedInstanceWriteNeedsReconciliation(t *testing.T) {
	router := newZKMetadataStoreRouter(t, meshresource.RPCInstanceKind, meshresource.RPCInstanceMetadataKind, meshresource.NacosServiceKind)
	st := router[meshresource.RPCInstanceKind]
	router[meshresource.RPCInstanceKind] = failedInstanceStore{st}
	sub := NewNacosServiceEventSubscriber(&zkMetadataEmitter{}, router)
	sub.CollectAvailability = true
	service := meshresource.NewNacosServiceResourceWithAttributes("orders", "mesh")
	service.Spec.Instances = []*meshproto.NacosInstance{{Ip: "127.0.0.1", Port: 20880}}
	require.NoError(t, router[meshresource.NacosServiceKind].Add(service))
	poll := events.NewResourceChangedEvent(cache.Updated, service, service)
	require.ErrorContains(t, sub.ProcessEvent(poll), "instance write failed")
	router[meshresource.RPCInstanceKind] = st
	require.NoError(t, sub.ProcessEvent(poll))
	require.Len(t, st.List(), 1)
}

type transientDeleteStore struct {
	store.ResourceStore
	attempts int
}

func (s *transientDeleteStore) Delete(obj any) error {
	s.attempts++
	if s.attempts == 1 {
		return errors.New("temporary delete failure")
	}
	return s.ResourceStore.Delete(obj)
}

func TestNacosTerminalConsumerDeleteRetriesOnce(t *testing.T) {
	router := newZKMetadataStoreRouter(t, meshresource.ServiceConsumerMetadataKind, meshresource.LifecycleEventKind)
	st := &transientDeleteStore{ResourceStore: router[meshresource.ServiceConsumerMetadataKind]}
	router[meshresource.ServiceConsumerMetadataKind] = st
	sub := NewNacosServiceEventSubscriber(&zkMetadataEmitter{}, router)
	sub.CollectAvailability = true
	consumer := meshresource.NewNacosServiceResourceWithAttributes("consumers:demo.Orders::", "demo")
	consumer.Spec.Instances = []*meshproto.NacosInstance{{Metadata: map[string]string{"application": "client", "interface": "demo.Orders"}}}
	require.NoError(t, sub.ProcessEvent(events.NewResourceChangedEvent(cache.Added, nil, consumer)))
	require.Len(t, st.List(), 1)
	tombstone := meshresource.NewNacosServiceResourceWithAttributes(consumer.Name, consumer.Mesh)
	require.NoError(t, sub.ProcessEvent(events.NewResourceChangedEvent(cache.Deleted, tombstone, nil)))
	require.Equal(t, 2, st.attempts)
	require.Empty(t, st.List())
}

func TestLastNacosProviderDeleteReconcilesStaleMetadata(t *testing.T) {
	router := newZKMetadataStoreRouter(t, meshresource.RPCInstanceMetadataKind)
	metadata := &transientDeleteStore{ResourceStore: router[meshresource.RPCInstanceMetadataKind]}
	router[meshresource.RPCInstanceMetadataKind] = metadata
	out := &zkMetadataEmitter{}
	sub := NewNacosServiceEventSubscriber(out, router)
	sub.CollectAvailability = true
	raw := meshresource.NewNacosServiceResourceWithAttributes("providers:com.example.Orders::", "mesh")
	raw.Spec.Instances = []*meshproto.NacosInstance{{Ip: "127.0.0.1", Port: 20880, Healthy: true, Enabled: true, Weight: 1, Metadata: map[string]string{"path": "/com.example.Orders", constants.ProtocolKey: "tri"}}}
	require.NoError(t, sub.ProcessEvent(events.NewResourceChangedEvent(cache.Added, nil, raw)))
	require.Len(t, metadata.ListKeys(), 1)
	deletion := events.NewResourceChangedEvent(cache.Deleted, raw, nil)
	require.ErrorContains(t, sub.ProcessEvent(deletion), "temporary delete failure")
	require.Len(t, metadata.ListKeys(), 1)
	require.NoError(t, sub.ProcessEvent(deletion))
	require.Empty(t, metadata.ListKeys())
	require.Len(t, out.events, 2)
	require.Equal(t, cache.Deleted, out.events[1].Type())
}
