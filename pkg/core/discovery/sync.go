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

package discovery

import (
	"strings"
	"sync"
	"sync/atomic"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/tools/cache"

	"github.com/apache/dubbo-admin/pkg/core/controller"
	"github.com/apache/dubbo-admin/pkg/core/events"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
)

type SyncState struct {
	InitialSyncComplete bool
	Healthy             bool
	Generation          uint64
}

type watchedInformer struct {
	informer   controller.Informer
	health     atomic.Bool
	generation atomic.Uint64
}

type trackedListerWatcher struct {
	cache.ListerWatcher
	health *atomic.Bool
}

func (item *watchedInformer) observe(source cache.ListerWatcher) cache.ListerWatcher {
	return &trackedListerWatcher{ListerWatcher: source, health: &item.health}
}

func (w *trackedListerWatcher) List(options metav1.ListOptions) (runtime.Object, error) {
	list, err := w.ListerWatcher.List(options)
	// Some sources validate the snapshot again when Watch starts.
	if _, reports := w.ListerWatcher.(interface{ SetWatchHealthHandler(func(error)) }); err != nil || !reports {
		w.health.Store(err == nil)
	}
	return list, err
}

func (w *trackedListerWatcher) Watch(options metav1.ListOptions) (watch.Interface, error) {
	stream, err := w.ListerWatcher.Watch(options)
	if err != nil {
		w.health.Store(false)
	}
	return stream, err
}

func (d *discoveryComponent) SyncState(mesh string) SyncState {
	informers := d.watched[mesh]
	if len(informers) == 0 {
		return SyncState{}
	}
	state := SyncState{InitialSyncComplete: true, Healthy: true}
	for _, item := range informers {
		if !item.informer.HasSynced() || item.informer.IsStopped() {
			state.InitialSyncComplete = false
		}
		if !item.health.Load() || item.informer.IsStopped() {
			state.Healthy = false
		}
		state.Generation += item.generation.Load()
	}
	for _, normalization := range d.normalizations {
		if !normalization.healthy(mesh) {
			state.Healthy = false
		}
	}
	return state
}

type trackedEmitter struct {
	events.Emitter
	generation *atomic.Uint64
}

func (e trackedEmitter) Send(event events.Event) {
	e.generation.Add(1)
	defer e.generation.Add(1)
	e.Emitter.Send(event)
}

// Normalization must finish before an informer can report synchronized. Errors
// remain unhealthy until the failed Resource is successfully reconciled.
type trackedNormalization struct {
	events.Subscriber
	mu       sync.Mutex
	failures map[string]normalizationFailure
}

type normalizationFailure struct {
	mesh     string
	consumer bool
}

func (s *trackedNormalization) AsyncEnabled() bool { return false }

func (s *trackedNormalization) ProcessEvent(event events.Event) error {
	resource := event.NewObj()
	if resource == nil {
		resource = event.OldObj()
	}
	err := s.Subscriber.ProcessEvent(event)
	if resource != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		key := resource.ResourceKey()
		if err == nil {
			delete(s.failures, key)
			return nil
		}
		// A failed consumer write still needs the next poll, but says nothing
		// about providers. Failed deletions are retried by the source.
		raw, nacos := resource.(*meshresource.NacosServiceResource)
		consumer := nacos && strings.HasPrefix(raw.Name, "consumers:")
		if consumer && event.Type() == cache.Deleted {
			delete(s.failures, key)
		} else {
			s.failures[key] = normalizationFailure{mesh: resource.ResourceMesh(), consumer: consumer}
		}
	}
	return err
}

// With synchronous normalization a matching raw snapshot needs another
// notification only when its last projection failed.
func (d *discoveryComponent) needsSync(resource coremodel.Resource) bool {
	for _, sub := range d.normalizations {
		if sub.failed(resource.ResourceKey()) {
			return true
		}
	}
	return false
}

func (s *trackedNormalization) failed(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, failed := s.failures[key]
	return failed
}

func (s *trackedNormalization) healthy(mesh string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, failure := range s.failures {
		if !failure.consumer && failure.mesh == mesh {
			return false
		}
	}
	return true
}

func (d *discoveryComponent) trackNormalization(sub events.Subscriber) events.Subscriber {
	if !d.mcpEnabled {
		return sub
	}
	tracked := &trackedNormalization{Subscriber: sub, failures: make(map[string]normalizationFailure)}
	d.normalizations = append(d.normalizations, tracked)
	return tracked
}

func (d *discoveryComponent) markWatchError(item *watchedInformer) cache.WatchErrorHandler {
	return func(_ *cache.Reflector, _ error) {
		item.health.Store(false)
	}
}
