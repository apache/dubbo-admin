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
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"time"

	"github.com/go-logr/zapr"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/apimachinery/pkg/watch"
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
	// IsStopped reports whether the informer has already been stopped.
	// Adding event handlers to already stopped informers is not possible.
	// An informer already stopped will never be started again.
	IsStopped() bool
	// HasSynced reports initial cache sync for the active run only.
	HasSynced() bool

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
	// RequireInitialSync waits for successful writes and subscriber delivery
	// during initial discovery and before removing a source row on watch deletes.
	RequireInitialSync bool
	// ActiveCheck fences writes from a leadership term that has expired.
	ActiveCheck func() bool
	// WriteGuard fences the source store and all derived subscriber writes.
	WriteGuard store.WriteGuard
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
	inventory  *checkedQueue
	// listerWatcher is where we got our initial list of objects and where we perform a watch from.
	listerWatcher cache.ListerWatcher
	// emitter is used to emit events to events.EventBus
	emitter events.Emitter
	// objectType is an example object of the type this informer is expected to handle. If set, an event
	// with an object with a mismatching type is dropped instead of being delivered to listeners.
	objectType runtime.Object
	// resyncCheckPeriod is how often we want the reflector's resync timer to fire so it can call
	// ShouldResync to check if any of our listeners need a resync.
	resyncCheckPeriod  time.Duration
	requireInitialSync bool
	activeCheck        func() bool
	writeGuard         store.WriteGuard

	started, stopped bool
	synced           bool
	watchStarted     bool
	pending          map[string]bool
	stopCh           <-chan struct{}
	startedLock      sync.Mutex
	// blockDeltas gives a way to stop all event distribution so that a late event handler
	// can safely join the shared informer.
	blockDeltas sync.Mutex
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
	return &informer{
		indexer:            store,
		listerWatcher:      lw,
		emitter:            emitter,
		keyFunc:            keyFunc,
		resyncCheckPeriod:  options.ResyncPeriod,
		requireInitialSync: options.RequireInitialSync,
		activeCheck:        options.ActiveCheck,
		writeGuard:         options.WriteGuard,
		pending:            make(map[string]bool),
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

// DeltaFIFO's KnownObjects.ListKeys cannot report a failed inventory.
// Read it before mutating the queue so the reflector retries the full list.
type checkedKeyLister interface {
	ListKeysWithError() ([]string, error)
	GetByKey(string) (any, bool, error)
}

type checkedQueue struct {
	*cache.DeltaFIFO
	checkedKeyLister
	mu          sync.Mutex
	known       map[string]struct{}
	initialized bool
}

// DeltaFIFO calls ListKeys and the Pop callback under the same FIFO lock.
// Once the initial inventory succeeds, track applied writes there instead
// of taking a new snapshot while a popped key may still be in flight.
func (q *checkedQueue) ListKeys() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	keys := make([]string, 0, len(q.known))
	for key := range q.known {
		keys = append(keys, key)
	}
	return keys
}

func (q *checkedQueue) inventory() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.initialized {
		keys, err := q.ListKeysWithError()
		if err != nil {
			return fmt.Errorf("list known informer keys: %w", err)
		}
		q.initialized = true
		for _, key := range keys {
			q.known[key] = struct{}{}
		}
	}
	return nil
}

func (q *checkedQueue) Replace(items []any, version string) error {
	if err := q.inventory(); err != nil {
		return err
	}
	return q.DeltaFIFO.Replace(items, version)
}

// record runs inside the FIFO's Pop callback. Track each successful delta
// even if a subsequent delta in the same batch fails.
func (q *checkedQueue) record(key string, present bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if present {
		q.known[key] = struct{}{}
	} else {
		delete(q.known, key)
	}
}

// A failed write can still have committed. Keep an unreadable key in the
// inventory so Replace rechecks it under the FIFO lock. If that lookup also
// fails, the resulting tombstone retries by key before reporting a deletion.
func (q *checkedQueue) confirmUpsert(resource model.Resource, writeErr error) error {
	key := resource.ResourceKey()
	current, exists, err := q.checkedKeyLister.GetByKey(key)
	q.record(key, exists || err != nil)
	if err == nil && exists && store.MatchesResource(current, resource) {
		return nil
	}
	return writeErr
}

// DeltaFIFO counts only its first Replace towards HasSynced. Track the keys
// of every list before the first successful Watch, including missing keys
// that Replace turns into tombstones. Both callbacks run under the FIFO lock,
// so an earlier Pop cannot clear a later list's work.
type initialKnownObjects struct {
	cache.KeyListerGetter
	track func(...string)
}

func (k initialKnownObjects) ListKeys() []string {
	keys := k.KeyListerGetter.ListKeys()
	k.track(keys...)
	return keys
}

func (s *informer) trackInitial(keys ...string) {
	s.startedLock.Lock()
	defer s.startedLock.Unlock()
	if !s.watchStarted {
		for _, key := range keys {
			s.pending[key] = true
		}
	}
}

func (s *informer) transformInitial(obj any) (any, error) {
	if s.transform != nil {
		var err error
		obj, err = s.transform(obj)
		if err != nil {
			return nil, err
		}
	}
	if resource, ok := obj.(model.Resource); ok {
		s.trackInitial(resource.ResourceKey())
	}
	return obj, nil
}

// A successful List can drain before the first Watch has even started.
// Keep client-go's context-aware methods when observing watch establishment.
func (s *informer) discoveryListWatch() cache.ListerWatcher {
	lw := cache.ToListerWatcherWithContext(s.listerWatcher)
	return &cache.ListWatch{
		ListWithContextFunc: lw.ListWithContext,
		WatchFuncWithContext: func(ctx context.Context, options metav1.ListOptions) (watch.Interface, error) {
			w, err := lw.WatchWithContext(ctx, options)
			if err == nil && w != nil {
				s.startedLock.Lock()
				s.watchStarted = true
				s.startedLock.Unlock()
			}
			return w, err
		},
	}
}

func (s *informer) Run(stopCh <-chan struct{}) {
	defer utilruntime.HandleCrash()
	defer func() {
		s.startedLock.Lock()
		defer s.startedLock.Unlock()
		s.stopped = true // Don't want any new listeners
	}()

	if s.HasStarted() {
		klog.Warningf("The informer has started, run more than once is not allowed")
		return
	}

	func() {
		s.startedLock.Lock()
		defer s.startedLock.Unlock()
		zapLogr := zapr.NewLogger(logger.Logger())
		options := cache.DeltaFIFOOptions{
			KnownObjects:          s.indexer,
			EmitDeltaTypeReplaced: true,
			Transformer:           s.transform,
			Logger:                &zapLogr,
			KeyFunction:           s.keyFunc,
		}
		if lister, ok := s.indexer.(checkedKeyLister); ok && s.requireInitialSync {
			queue := &checkedQueue{checkedKeyLister: lister, known: make(map[string]struct{})}
			options.KnownObjects = queue
			s.inventory = queue
		}
		if s.requireInitialSync {
			options.KnownObjects = initialKnownObjects{options.KnownObjects, s.trackInitial}
			options.Transformer = s.transformInitial
		}
		deltas := cache.NewDeltaFIFOWithOptions(options)
		var fifo cache.Queue = deltas
		if s.inventory != nil {
			s.inventory.DeltaFIFO = deltas
			fifo = s.inventory
		}

		// We turn off the resync mechanism because we don't want to re-list all objects.
		cfg := &cache.Config{
			Queue:             fifo,
			ListerWatcher:     s.listerWatcher,
			ObjectType:        s.objectType,
			FullResyncPeriod:  s.resyncCheckPeriod,
			ShouldResync:      s.ShouldResync,
			Process:           s.HandleDeltas,
			WatchErrorHandler: s.watchErrorHandler,
		}

		if s.requireInitialSync {
			cfg.ListerWatcher = s.discoveryListWatch()
		}
		s.controller = cache.New(cfg)
		s.stopCh = stopCh
		s.started = true
	}()

	// DeltaFIFO holds its lock while applying changes to the store. Wait for
	// initial sync off the HTTP path so probes never wait on that lock.
	ctrl := s.controller
	go func() {
		if !cache.WaitForCacheSync(stopCh, ctrl.HasSynced) {
			return
		}
		s.startedLock.Lock()
		defer s.startedLock.Unlock()
		if s.stopCh == stopCh && !s.stopped {
			s.synced = true
		}
	}()
	ctrl.Run(stopCh)
}

func (s *informer) HasSynced() bool {
	s.startedLock.Lock()
	defer s.startedLock.Unlock()
	// The original run's stop channel closes on leadership loss, even
	// before Run returns. A late sync cannot qualify a subsequent term.
	select {
	case <-s.stopCh:
		return false
	default:
		return s.synced && (!s.requireInitialSync || s.watchStarted) && len(s.pending) == 0 && !s.stopped
	}
}

func (s *informer) HasStarted() bool {
	s.startedLock.Lock()
	defer s.startedLock.Unlock()
	return s.started
}

// ShouldResync if the informer's resyncPeriod is non-zero, resync will be periodically triggered.
func (s *informer) ShouldResync() bool {
	return s.resyncCheckPeriod != 0
}

// HandleDeltas is called for each delta when pop out from queue.
func (s *informer) HandleDeltas(obj interface{}, isInInitialList bool) error {
	s.blockDeltas.Lock()
	defer s.blockDeltas.Unlock()

	deltas, ok := obj.(cache.Deltas)
	if !ok {
		return errors.New("object given as Process argument is not Deltas")
	}
	ctx := wait.ContextForChannel(s.stopCh)
	for i, delta := range deltas {
		key := ""
		if s.requireInitialSync {
			switch obj := delta.Object.(type) {
			case cache.DeletedFinalStateUnknown:
				key = obj.Key
			case model.Resource:
				key = obj.ResourceKey()
			}
		}
		waitForDelivery := s.requireInitialSync && (isInInitialList || delta.Type == cache.Deleted || s.isPending(key))
		err := s.processDelta(ctx, delta, waitForDelivery)
		invalid := waitForDelivery && errors.Is(err, events.ErrInvalidData)
		if err != nil && !invalid {
			// Pop already removed the entire batch. A newer delta for this
			// same key supersedes a failed best-effort watch upsert.
			if s.requireInitialSync && !waitForDelivery && i+1 < len(deltas) && ctx.Err() == nil {
				continue
			}
			return err
		}
		// Invalid subscriber data still has a persisted source row.
		if s.inventory != nil && !(invalid && delta.Type == cache.Deleted) {
			s.inventory.record(key, delta.Type != cache.Deleted)
		}
		if invalid {
			// Release Pop's queue lock. Only a new value or deletion for
			// this key can repair the initial list, possibly in this batch.
			s.startedLock.Lock()
			s.pending[key] = true
			s.startedLock.Unlock()
			continue
		}
		// A single Pop can contain multiple list attempts for the same key.
		if waitForDelivery && i == len(deltas)-1 {
			s.startedLock.Lock()
			delete(s.pending, key)
			s.startedLock.Unlock()
		}
	}
	return nil
}

func (s *informer) isPending(key string) bool {
	s.startedLock.Lock()
	defer s.startedLock.Unlock()
	return s.pending[key]
}

// Keep transient retries on the failed stage. For both list and watch
// deletions, the stored source row is the next leader's replay record
// until all derived changes are acknowledged.
func (s *informer) processDelta(ctx context.Context, delta cache.Delta, waitForDelivery bool) error {
	emitter, acknowledged := s.emitter.(events.InitialEmitter)
	deferDelete := waitForDelivery && acknowledged && delta.Type == cache.Deleted
	var event events.Event
	delivered := false
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if s.activeCheck != nil && !s.activeCheck() {
			return context.Canceled
		}
		var err error
		if event == nil {
			event, err = s.applyDelta(delta, deferDelete)
			event = events.WithWriteGuard(ctx, event, s.writeGuard)
		}
		if event != nil && !delivered {
			if !waitForDelivery || !acknowledged {
				s.emitter.Send(event)
				return nil
			}
			err = emitter.SendInitial(ctx, event)
			delivered = err == nil
		}
		if delivered && deferDelete {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			err = events.DeleteInitial(s.indexer, event.OldObj())
		}
		if err == nil {
			return nil
		}
		logger.Errorf("failed to process informer delta %s: %v", delta.Type, err)
		if !waitForDelivery || errors.Is(err, events.ErrInvalidData) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (s *informer) applyDelta(delta cache.Delta, deferDelete bool) (events.Event, error) {
	resource, err := s.toResource(delta.Object)
	if err != nil || resource == nil {
		return nil, err
	}
	switch delta.Type {
	case cache.Sync, cache.Replaced, cache.Added, cache.Updated:
		old, exists, err := s.indexer.Get(resource)
		if err != nil {
			return nil, err
		}
		if exists {
			err = s.indexer.Update(resource)
		} else {
			err = s.indexer.Add(resource)
		}
		if err != nil && s.inventory != nil {
			err = s.inventory.confirmUpsert(resource, err)
		}
		if err != nil {
			return nil, err
		}
		if exists {
			return events.NewResourceChangedEvent(cache.Updated, old.(model.Resource), resource), nil
		}
		return events.NewResourceChangedEvent(cache.Added, nil, resource), nil
	case cache.Deleted:
		if !deferDelete {
			if err := s.indexer.Delete(resource); err != nil {
				return nil, err
			}
		}
		return events.NewResourceChangedEvent(cache.Deleted, resource, nil), nil
	}
	return nil, nil
}

func (s *informer) toResource(obj interface{}) (model.Resource, error) {
	object := obj
	if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		logger.Debugf("informer resolved tombstone object during delete handling, key: %s", tombstone.Key)
		object = tombstone.Obj
		if object == nil {
			// Replace can lose the object on a transient KnownObjects read
			// failure. Re-read by key on each retry. Absence is success.
			current, exists, err := s.indexer.GetByKey(tombstone.Key)
			if err != nil || !exists {
				return nil, err
			}
			object = current
		}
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

// IsStopped reports whether the informer has already been stopped.
func (s *informer) IsStopped() bool {
	s.startedLock.Lock()
	defer s.startedLock.Unlock()
	return s.stopped
}
