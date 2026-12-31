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

package events

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/client-go/tools/cache"

	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/core/resource/model"
)

type rejectingSubscriber struct{ async bool }

func (s rejectingSubscriber) AsyncEnabled() bool               { return s.async }
func (s rejectingSubscriber) Name() string                     { return "test" }
func (s rejectingSubscriber) ResourceKind() model.ResourceKind { return meshresource.NacosServiceKind }
func (s rejectingSubscriber) ProcessEvent(Event) error         { return errors.New("write failed") }

func TestFailedFinalNotification(t *testing.T) {
	for _, async := range []bool{false, true} {
		b := &eventBus{subscriberDir: make(map[model.ResourceKind][]*subscriberState), bufferSize: 1}
		require.NoError(t, b.Subscribe(rejectingSubscriber{async: async}))
		raw := meshresource.NewNacosServiceResourceWithAttributes("orders", "mesh")
		if async {
			b.Send(NewResourceChangedEvent(cache.Sync, raw, raw))
		}
		failed := 0
		deletion := NewResourceChangedEvent(cache.Deleted, raw, nil)
		deletion.OnFailure = func() { failed++ }
		b.Send(deletion)
		require.Equal(t, 1, failed)
		b.WaitForDone()
	}
}
