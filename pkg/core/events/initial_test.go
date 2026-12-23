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
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"k8s.io/client-go/tools/cache"

	logcfg "github.com/apache/dubbo-admin/pkg/config/log"
	"github.com/apache/dubbo-admin/pkg/core/logger"
	mesh "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/core/resource/model"
)

type asyncSubscriber struct {
	kind    model.ResourceKind
	process func(Event) error
}

func (s asyncSubscriber) Name() string                     { return string(s.kind) }
func (s asyncSubscriber) ResourceKind() model.ResourceKind { return s.kind }
func (s asyncSubscriber) AsyncEnabled() bool               { return true }
func (s asyncSubscriber) ProcessEvent(event Event) error   { return s.process(event) }

func TestInitialDeliveryWaitsForCapacityAndDerivedWrites(t *testing.T) {
	logger.Init(&logcfg.Config{Level: logcfg.LevelError, OutputPath: os.DevNull})
	bus := &eventBus{bufferSize: 1, subscriberDir: make(map[model.ResourceKind][]*subscriberState)}
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(bus.WaitForDone)
	t.Cleanup(unblock)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Block the drainer, then fill its only free queue slot with a live event.
	child := NewResourceChangedEvent(cache.Added, nil, mesh.NewApplicationResourceWithAttributes("app", "mesh"))
	var processed atomic.Int32
	require.NoError(t, bus.Subscribe(asyncSubscriber{mesh.ApplicationKind, func(event Event) error {
		switch processed.Add(1) {
		case 1:
			close(entered)
			<-release
		case 3:
			return errors.New("transient failure writing application")
		}
		return nil
	}}))
	parentStarted := make(chan struct{})
	require.NoError(t, bus.Subscribe(asyncSubscriber{mesh.ServiceProviderMetadataKind, func(event Event) error {
		DerivedEmitter(event, bus).Send(child)
		close(parentStarted)
		return nil
	}}))
	require.NoError(t, bus.Start(nil, nil))
	bus.Send(child)
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	bus.Send(child)
	parent := NewResourceChangedEvent(cache.Added, nil, mesh.NewServiceProviderMetadataResourceWithAttributes("provider", "mesh"))
	done := make(chan error, 1)
	go func() { done <- bus.SendInitial(ctx, parent) }()
	select {
	case <-parentStarted:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case err := <-done:
		t.Fatalf("completed with a full child queue: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	unblock()
	require.NoError(t, <-done)
	require.Equal(t, int32(4), processed.Load())
}

func TestCanceledInitialDeliverySkipsQueuedEvent(t *testing.T) {
	bus := &eventBus{bufferSize: 1, subscriberDir: make(map[model.ResourceKind][]*subscriberState)}
	var calls atomic.Int32
	require.NoError(t, bus.Subscribe(asyncSubscriber{mesh.ApplicationKind, func(Event) error {
		calls.Add(1)
		return nil
	}}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	event := NewResourceChangedEvent(cache.Added, nil, mesh.NewApplicationResourceWithAttributes("app", "mesh"))
	done := make(chan error, 1)
	go func() { done <- bus.SendInitial(ctx, event) }()
	queue := bus.subscriberDir[mesh.ApplicationKind][0].ch
	require.Eventually(t, func() bool { return len(queue) == 1 }, time.Second, time.Millisecond)
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	require.NoError(t, bus.Start(nil, nil))
	bus.WaitForDone()
	require.Zero(t, calls.Load())
}

func TestInitialInsertRequiresMatchingReadback(t *testing.T) {
	desired := mesh.NewApplicationResourceWithAttributes("orders", "mesh")
	existing := mesh.NewApplicationResourceWithAttributes("orders", "mesh")
	existing.Spec.InstanceCount = 3
	st := &cache.FakeCustomStore{
		AddFunc: func(any) error { return context.DeadlineExceeded },
		GetByKeyFunc: func(key string) (any, bool, error) {
			require.Equal(t, desired.ResourceKey(), key)
			return existing, true, nil
		},
	}
	initial := &initialEvent{ctx: t.Context()}
	require.ErrorIs(t, AddResource(initial, st, desired), context.DeadlineExceeded)
	require.EqualValues(t, 3, existing.Spec.InstanceCount)
	existing.Spec.InstanceCount = 0
	require.NoError(t, AddResource(initial, st, desired))
	require.ErrorIs(t, AddResource(&eventBus{}, st, desired), context.DeadlineExceeded)
}

func TestInitialRetryRechecksWriteOperation(t *testing.T) {
	logger.Init(&logcfg.Config{Level: logcfg.LevelError, OutputPath: os.DevNull})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	initial := &initialEvent{ctx: ctx}
	desired := mesh.NewRPCInstanceResourceWithAttributes("orders", "mesh")
	desired.Spec.Port = 20880
	other := mesh.NewRPCInstanceResourceWithAttributes("orders", "mesh")
	var stored any
	var writes []string
	st := &cache.FakeCustomStore{
		GetByKeyFunc: func(string) (any, bool, error) { return stored, stored != nil, nil },
		AddFunc: func(any) error {
			writes = append(writes, "add")
			stored = other
			return context.DeadlineExceeded
		},
		UpdateFunc: func(obj any) error {
			writes = append(writes, "update")
			stored = obj
			return context.DeadlineExceeded
		},
	}
	event := NewResourceChangedEvent(cache.Added, nil, desired)
	require.NoError(t, UpsertAndNotify(initial, st, event))
	require.Equal(t, []string{"add", "update"}, writes)
	require.Equal(t, []Event{event}, initial.children)
}

func TestInitialBatchRetriesOnlyFailedWrite(t *testing.T) {
	logger.Init(&logcfg.Config{Level: logcfg.LevelError, OutputPath: os.DevNull})
	bus := &eventBus{subscriberDir: make(map[model.ResourceKind][]*subscriberState)}
	attempts := [2]int{}
	delivered := 0
	require.NoError(t, bus.Subscribe(asyncSubscriber{mesh.ApplicationKind, func(Event) error {
		delivered++
		return nil
	}}))
	require.NoError(t, bus.Subscribe(asyncSubscriber{mesh.NacosServiceKind, func(parent Event) error {
		emitter := DerivedEmitter(parent, bus)
		for i, name := range []string{"one", "two"} {
			err := RetryInitialWrite(emitter, func() error {
				attempts[i]++
				if i == 1 && attempts[i] == 1 {
					return errors.New("second write failed")
				}
				return nil
			})
			if err != nil {
				return err
			}
			emitter.Send(NewResourceChangedEvent(cache.Added, nil, mesh.NewApplicationResourceWithAttributes(name, "mesh")))
		}
		return nil
	}}))
	require.NoError(t, bus.Start(nil, nil))
	t.Cleanup(bus.WaitForDone)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	event := NewResourceChangedEvent(cache.Added, nil, mesh.NewNacosServiceResourceWithAttributes("svc", "mesh"))
	require.NoError(t, bus.SendInitial(ctx, event))
	require.Equal(t, [2]int{1, 2}, attempts)
	require.Equal(t, 2, delivered)
}
