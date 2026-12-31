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
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store"
	"github.com/apache/dubbo-admin/pkg/store/memory"
)

type registryEventRouter struct {
	store.Router
	events store.ResourceStore
}

func (r registryEventRouter) ResourceKindRoute(model.ResourceKind) (store.ResourceStore, error) {
	return r.events, nil
}

func TestRegistryEventNames(t *testing.T) {
	for _, tc := range []struct{ source, category, app, suffix string }{
		{"zookeeper", "metadata", "shop", "[A-Z2-7]{13}"},
		{"zookeeper", "metadata", strings.Repeat("店", 300), "[A-Z2-7]{13}"},
		{"nacos", "metadata", "shop", "nacos-metadata-added-shop-Orders"},
		{"zookeeper", "config", "shop", "zookeeper-config-added-shop-Orders"},
	} {
		st := memory.NewMemoryResourceStore(meshresource.LifecycleEventKind)
		require.NoError(t, st.Init(nil))
		RecordRegistryEvent(registryEventRouter{events: st}, RegistryEventInput{
			Mesh: "prod", SourceType: tc.source, Category: tc.category, Action: "added",
			AppName: tc.app, ServiceName: "Orders", Message: "added",
		})
		keys := st.ListKeys()
		require.Len(t, keys, 1)
		require.Regexp(t, "^prod/[0-9]{19}-"+tc.suffix+"$", keys[0])
	}
}

func TestZKEventClock(t *testing.T) {
	clock := newZKEventClock()
	now := time.Unix(1770000000, 0)
	names := make([]string, 128)
	var wg sync.WaitGroup
	for i := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			names[i] = clock.next(now)
		}()
	}
	wg.Wait()
	sort.Strings(names)
	for i, name := range names {
		require.Equal(t, fmt.Sprintf("%d-%s", now.UnixNano()+int64(i), clock.writer), name)
	}
	require.Greater(t, clock.next(now.Add(-time.Hour)), names[len(names)-1])
}
