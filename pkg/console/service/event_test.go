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

package service

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/apache/dubbo-admin/pkg/console/model"
	"github.com/apache/dubbo-admin/pkg/core/discovery/subscriber"
	"github.com/apache/dubbo-admin/pkg/core/manager"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store"
	"github.com/apache/dubbo-admin/pkg/store/memory"
)

func TestLongZKMetadataEventQueries(t *testing.T) {
	router := &testRouter{stores: map[coremodel.ResourceKind]store.ResourceStore{}}
	for _, kind := range []coremodel.ResourceKind{meshresource.InstanceKind, meshresource.LifecycleEventKind} {
		st := memory.NewMemoryResourceStore(kind)
		require.NoError(t, st.Init(nil))
		router.stores[kind] = st
	}
	ctx := &testContext{rm: manager.NewResourceManager(router, nil)}
	app := strings.Repeat("a", 220)
	service := strings.Repeat("订", 34)
	for _, suffix := range []string{"甲", "乙", "甲"} {
		subscriber.RecordRegistryEvent(router, subscriber.RegistryEventInput{
			Mesh: "mesh", SourceType: "zookeeper", Category: "metadata", Action: "updated",
			AppName: app, ServiceName: service + suffix, Message: "updated " + suffix,
		})
	}
	req := &model.EventQueryReq{Mesh: "mesh", AppName: app, ServiceName: service + "甲", PageReq: coremodel.PageReq{PageSize: 1, PageOffset: 1}}
	got, err := ListServiceEvents(ctx, req)
	require.NoError(t, err)
	require.Equal(t, 2, got.Total)
	require.Len(t, got.List, 1)
	require.Equal(t, "updated 甲", got.List[0].Message)
	req.ServiceName = service
	got, err = ListServiceEvents(ctx, req)
	require.NoError(t, err)
	require.Equal(t, 3, got.Total)
	got, err = ListApplicationEvents(ctx, req)
	require.NoError(t, err)
	require.Equal(t, 3, got.Total)
}
