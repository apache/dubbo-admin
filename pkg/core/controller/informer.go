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

package controller

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/go-logr/zapr"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/tools/cache"
	"k8s.io/klog/v2"

	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	"github.com/apache/dubbo-admin/pkg/core/events"
	"github.com/apache/dubbo-admin/pkg/core/logger"
	"github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store"
)

// Informer is transferred from cache.SharedInformer, and modified to support event distribution in events.EventBus
type Informer interface {
	// Run starts and runs the shared informer, returning after it stops.
	// The informer will be stopped when stopCh is closed.
	Run(stopCh <-chan struct{})
	HasSynced() bool
	SetWatchErrorHandler(handler cache.WatchErrorHandler) error
	// IsStopped reports whether the informer has already been stopped.
	// Adding event handlers to already stopped informers is not possible.
	// An informer already stopped will never be started again.
	IsStopped() bool

	// SetTransform The TransformFunc is called for each object which is about to be stored.
	//
	// This function is intended for you to take the opportunity to
	// remove, transform, or normalize fields. One use case is to strip unused
	// metadata fields out of objects to save on RAM cost.
	//
	// Must be set before starting the informer.
	//
	// Please see the comment on TransformFunc for more details.
	SetTransform(handler cache.TransformFunc) error
}

// Options configures an informer.
type Options struct {
	// ResyncPeriod is the default event handler resync period and resync check
	// period. If unset/unspecified, these are defaulted to 0 (do not resync).
	ResyncPeriod time.Duration
	// ObserveListWatch decorates the reflector only. The source retains its retry and filtering policies.
	ObserveListWatch func(cache.ListerWatcher) cache.ListerWatcher
	// NeedsSync decides whether a suppressed write must still notify subscribers.
	NeedsSync func(model.Resource) bool
}

func ResourceKeyFunc(obj interface{}) (string, error) {
	if r, ok := obj.(model.Resource); ok {
		return r.ResourceKey(), nil
	}
	return "", bizerror.NewAssertionError("Resource", reflect.TypeOf(obj).Name())
}

// informer implements Informer and has three
// main components.  One is the cache.Indexer which provides curd operations for objects.
// The second main component is a cache.Controller that pulls
// objects/notifications using the ListerWatcher and pushes them into
// a cache.DeltaFIFO --- whose knownObjects is the informer's indexer
// --- while concurrently Popping Deltas values from that fifo and
// processing them with informer.HandleDeltas.  Each
// invocation of HandleDeltas, which is done with the fifo's lock
// held, processes each Delta in turn.  For each cache.Delta this both
// updates the store and emit the event to the events.EventBus
// The third main component is emitter, which is responsible for
// event distribution
type informer struct {
	// see store.ResourceStore
	indexer cache.Indexer
	// controller is the underlying cache.Controller that pop cache.Delta from the fifo queue
	controller cache.Controller
	// listerWatcher is where we got our initial list of objects and where we perform a watch from.
	listerWatcher cache.ListerWatcher
	watchSource   cache.ListerWatcher
	needsSync     func(model.Resource) bool
	// emitter is used to emit events to events.EventBus
	emitter events.Emitter
	// objectType is an example object of the type this informer is expected to handle. If set, an event
	// with an object with a mismatching type is dropped instead of being delivered to listeners.
	objectType runtime.Object
	// resyncCheckPeriod is how often we want the reflector's resync timer to fire so it can call
	// ShouldResync to check if any of our listeners need a resync.
	resyncCheckPeriod time.Duration

	started, stopped bool
	startedLock      sync.Mutex
	// blockDeltas gives a way to stop all event distribution so that a late event handler
	// can safely join the shared informer.
	blockDeltas sync.Mutex
	pending     map[string]*time.Timer
	deltaKey    cache.KeyFunc
	// Called whenever the ListAndWatch drops the connection with an error.
	watchErrorHandler cache.WatchErrorHandler
	// transform is an optional function that is called on each object before it is pushed into the queue.
	transform cache.TransformFunc
	// keyFunc see cache.KeyFunc
	keyFunc cache.KeyFunc
}

func NewInformerWithOptions(
	lw cache.ListerWatcher,
	emitter events.Emitter,
	store store.ResourceStore,
	keyFunc cache.KeyFunc,
	options Options) Informer {
	source := lw
	if options.ObserveListWatch != nil {
		source = options.ObserveListWatch(lw)
	}
	return &informer{
		indexer:           store,
		listerWatcher:     lw,
		watchSource:       source,
		needsSync:         options.NeedsSync,
		emitter:           emitter,
		keyFunc:           keyFunc,
		resyncCheckPeriod: options.ResyncPeriod,
	}
}

func (s *informer) SetWatchErrorHandler(handler cache.WatchErrorHandler) error {
	s.startedLock.Lock()
	defer s.startedLock.Unlock()

	if s.started {
		return fmt.Errorf("informer has already started")
	}

	s.watchErrorHandler = handler
	return nil
}

func (s *informer) SetTransform(handler cache.TransformFunc) error {
	s.startedLock.Lock()
	defer s.startedLock.Unlock()

	if s.started {
		return fmt.Errorf("informer has already started")
	}

	s.transform = handler
	return nil
}

func (s *informer) SetObjectType(objectType runtime.Object) error {
	s.startedLock.Lock()
	defer s.startedLock.Unlock()

	if s.started {
		return fmt.Errorf("informer has already started")
	}
	s.objectType = objectType
	return nil
}

func (s *informer) Run(stopCh <-chan struct{}) {
	defer utilruntime.HandleCrash()
	if !s.tryStart() {
		klog.Warningf("The informer has started, run more than once is not allowed")
		return
	}
	defer func() {
		s.startedLock.Lock()
		defer s.startedLock.Unlock()
		s.stopped = true // Don't want any new listeners
	}()

	// Individual watches can be replaced on a relist. The informer owns
	// the shared connection until its controller actually exits.
	if closer, ok := s.listerWatcher.(interface{ Close() }); ok {
		defer closer.Close()
	}

	func() {
		s.startedLock.Lock()
		defer s.startedLock.Unlock()
		zapLogr := zapr.NewLogger(logger.Logger())
		var known cache.KeyListerGetter = s.indexer
		if policy, ok := s.listerWatcher.(interface{ RetryFailedWrites() bool }); ok && policy.RetryFailedWrites() {
			s.pending = make(map[string]*time.Timer)
			known = s
		}
		fifo := cache.NewDeltaFIFOWithOptions(cache.DeltaFIFOOptions{
			KnownObjects:          known,
			EmitDeltaTypeReplaced: true,
			Transformer:           s.transform,
			Logger:                &zapLogr,
			KeyFunction:           s.keyFunc,
		})

		// We turn off the resync mechanism because we don't want to re-list all objects.
		cfg := &cache.Config{
			Queue:             fifo,
			ListerWatcher:     s.watchSource,
			ObjectType:        s.objectType,
			FullResyncPeriod:  s.resyncCheckPeriod,
			ShouldResync:      s.ShouldResync,
			Process:           s.HandleDeltas,
			WatchErrorHandler: s.watchErrorHandler,
		}

		if s.pending != nil {
			s.deltaKey = fifo.KeyOf
		}
		s.controller = cache.New(cfg)
	}()

	s.controller.Run(stopCh)
	s.blockDeltas.Lock()
	defer s.blockDeltas.Unlock()
	for _, timer := range s.pending {
		timer.Stop()
	}
	clear(s.pending)
}

func (s *informer) tryStart() bool {
	s.startedLock.Lock()
	defer s.startedLock.Unlock()
	if s.started {
		return false
	}
	s.started = true
	return true
}

func (s *informer) HasSynced() bool {
	s.startedLock.Lock()
	controller := s.controller
	s.startedLock.Unlock()
	// DeltaFIFO holds its lock through Process, so this also waits for the
	// current synchronous normalization without reversing its lock order.
	return controller != nil && controller.HasSynced()
}

// ShouldResync if the informer's resyncPeriod is non-zero, resync will be periodically triggered.
func (s *informer) ShouldResync() bool {
	return s.resyncCheckPeriod != 0
}

// DeltaFIFO must see failed additions too. Otherwise it drops a later
// delete (including one discovered on relist) before it can cancel the retry.
func (s *informer) ListKeys() []string {
	s.blockDeltas.Lock()
	defer s.blockDeltas.Unlock()
	keys := s.indexer.ListKeys()
	if len(s.pending) == 0 {
		return keys
	}
	for key := range s.pending {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

func (s *informer) GetByKey(key string) (interface{}, bool, error) {
	s.blockDeltas.Lock()
	defer s.blockDeltas.Unlock()
	obj, found, err := s.indexer.GetByKey(key)
	return obj, found || s.pending[key] != nil, err
}

// HandleDeltas is called for each delta when pop out from queue.
func (s *informer) HandleDeltas(obj interface{}, initial bool) error {
	s.blockDeltas.Lock()
	defer s.blockDeltas.Unlock()

	deltas, ok := obj.(cache.Deltas)
	if !ok {
		return errors.New("object given as Process argument is not Deltas")
	}
	err := s.applyDeltas(deltas, initial)
	// DeltaFIFO drops the entire batch on failure. A final deletion will
	// never appear in another poll, even if an earlier write failed.
	if err != nil && deltas.Newest().Type == cache.Deleted {
		if retry, ok := s.listerWatcher.(interface{ RetryDelete(model.Resource) }); ok {
			if res, convErr := s.toResource(deltas.Newest().Object); convErr == nil {
				retry.RetryDelete(res)
			}
		}
	}
	return err
}

func (s *informer) applyDeltas(deltas cache.Deltas, initial bool) error {
	if s.pending == nil {
		return s.writeDeltas(deltas, initial, "")
	}
	key, err := s.deltaKey(deltas)
	if err != nil {
		return err
	}
	if timer := s.pending[key]; timer != nil {
		timer.Stop()
		delete(s.pending, key)
	}
	if err = s.writeDeltas(deltas, initial, key); err != nil {
		s.retryLatest(key, *deltas.Newest(), initial)
	}
	return err
}

// Retry only the final state. A newer batch for the key supersedes this
// timer, even if its callback was already waiting for the informer lock.
func (s *informer) retryLatest(key string, delta cache.Delta, initial bool) {
	delay := 100 * time.Millisecond
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		s.blockDeltas.Lock()
		defer s.blockDeltas.Unlock()
		if s.pending[key] != timer {
			return
		}
		if err := s.writeDeltas(cache.Deltas{delta}, initial, key); err != nil {
			delay = min(2*delay, 5*time.Second)
			timer.Reset(delay)
			return
		}
		delete(s.pending, key)
	})
	s.pending[key] = timer
}

func (s *informer) writeDeltas(deltas cache.Deltas, initial bool, key string) error {
	// from oldest to newest
	for _, d := range deltas {
		// ZooKeeper deletes may carry only a path or a key-only tombstone.
		// Resolve the last stored value, even on a retry after a failed lookup.
		if d.Type == cache.Deleted && s.pending != nil {
			old, exists, err := s.indexer.GetByKey(key)
			if err != nil {
				return err
			}
			if !exists {
				continue
			}
			d.Object = old
		}
		resource, err := s.toResource(d.Object)
		if err != nil {
			logger.Errorf("cannot convert informer delta: %v", err)
			return err
		}
		switch d.Type {
		case cache.Sync, cache.Replaced, cache.Added, cache.Updated:
			if old, exists, err := s.indexer.Get(resource); err == nil && exists {
				// Only suppress a repeat once the store contains the desired state.
				// Initial delivery still rebuilds downstream resources on restart.
				previous := old.(model.Resource)
				if filter, ok := s.listerWatcher.(interface{ SkipUnchanged(cache.DeltaType) bool }); ok &&
					!initial && filter.SkipUnchanged(d.Type) &&
					model.Equal(previous.ResourceSpec(), resource.ResourceSpec()) &&
					maps.Equal(previous.ResourceMeta().Labels, resource.ResourceMeta().Labels) &&
					maps.Equal(previous.ResourceMeta().Annotations, resource.ResourceMeta().Annotations) {
					// An unchanged poll can still repair dropped downstream events.
					notify := d.Type == cache.Updated
					if s.needsSync != nil {
						notify = s.needsSync(previous)
					}
					if notify {
						s.EmitEvent(cache.Sync, previous, previous)
					}
					continue
				}
				if err := s.indexer.Update(resource); err != nil {
					logger.Errorf("failed to update resource in informer, cause: %v, resource: %s,", err, resource.String())
					return err
				}
				s.EmitEvent(cache.Updated, previous, resource)
			} else {
				if err := s.indexer.Add(resource); err != nil {
					logger.Errorf("failed to add resource to informer, cause %v, resource: %s,", err, resource.String())
					return err
				}
				s.EmitEvent(cache.Added, nil, resource)
			}
		case cache.Deleted:
			logger.Infof("informer processing delete delta, resource kind: %s, key: %s",
				resource.ResourceKind().ToString(), resource.ResourceKey())
			if err := s.indexer.Delete(resource); err != nil {
				logger.Errorf("failed to delete resource from informer, cause %v, resource: %s,", err, resource.String())
				return err
			}
			s.EmitEvent(cache.Deleted, resource, nil)
		}
	}
	return nil
}

func (s *informer) toResource(obj interface{}) (model.Resource, error) {
	object := obj
	if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		logger.Debugf("informer resolved tombstone object during delete handling, key: %s", tombstone.Key)
		object = tombstone.Obj
	}
	if resource, ok := object.(model.Resource); ok {
		return resource, nil
	}
	if s.transform != nil {
		transformed, err := s.transform(object)
		if err != nil {
			return nil, err
		}
		if resource, ok := transformed.(model.Resource); ok {
			return resource, nil
		}
		object = transformed
	}
	if object == nil {
		return nil, bizerror.NewAssertionError("Resource", "nil")
	}
	return nil, bizerror.NewAssertionError("Resource", reflect.TypeOf(object).Name())
}

// EmitEvent emits an event to the event bus.
func (s *informer) EmitEvent(typ cache.DeltaType, oldObj model.Resource, newObj model.Resource) {
	event := events.NewResourceChangedEvent(typ, oldObj, newObj)
	if source, ok := s.listerWatcher.(interface{ RetryNotification(model.Resource, func()) }); ok && typ == cache.Deleted {
		// The store has already removed this key. DeltaFIFO would discard a
		// second delete, so retry only the notification, after a fresh scan.
		event.OnFailure = func() {
			source.RetryNotification(oldObj, func() { s.EmitEvent(typ, oldObj, nil) })
		}
	}
	s.emitter.Send(event)
}

// IsStopped reports whether the informer has already been stopped.
func (s *informer) IsStopped() bool {
	s.startedLock.Lock()
	defer s.startedLock.Unlock()
	return s.stopped
}
