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
	"context"
	"fmt"
	"math"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"github.com/duke-git/lancet/v2/slice"
	"gorm.io/gorm"

	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	"github.com/apache/dubbo-admin/pkg/config/discovery"
	"github.com/apache/dubbo-admin/pkg/config/engine"
	storecfg "github.com/apache/dubbo-admin/pkg/config/store"
	"github.com/apache/dubbo-admin/pkg/core/controller"
	"github.com/apache/dubbo-admin/pkg/core/discovery/subscriber"
	"github.com/apache/dubbo-admin/pkg/core/events"
	"github.com/apache/dubbo-admin/pkg/core/leader"
	"github.com/apache/dubbo-admin/pkg/core/logger"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/runtime"
	"github.com/apache/dubbo-admin/pkg/core/store"
	"github.com/apache/dubbo-admin/pkg/core/store/index"
)

func init() {
	runtime.RegisterComponent(newDiscoveryComponent())
}

type Component interface {
	runtime.Component
	ResourceDiscovery
}

var _ Component = &discoveryComponent{}

type Informers []controller.Informer

// The reflector stops successful watches. An informer that never reaches
// Watch (including a failed initial List) still owns its registry client.
type ownedInformer struct {
	controller.Informer
	stop     func()
	stopOnce sync.Once
}

func (i *ownedInformer) Run(stop <-chan struct{}) {
	defer i.close()
	i.Informer.Run(stop)
}

func (i *ownedInformer) close() {
	i.stopOnce.Do(i.stop)
}

func releaseInformers(groups map[string]Informers) {
	for _, group := range groups {
		for _, informer := range group {
			if owned, ok := informer.(*ownedInformer); ok {
				owned.close()
			}
		}
	}
}

type discoveryTerm struct {
	stopOnce  sync.Once
	stop      chan struct{}
	informers map[string]Informers
	started   atomic.Bool
}

type discoveryComponent struct {
	configs             []*discovery.Config
	informers           map[string]Informers
	subscribers         []events.Subscriber
	eventBus            events.EventBus
	storeRouter         store.Router
	active              atomic.Pointer[discoveryTerm]
	leaderElection      *leader.LeaderElection
	needsLeaderElection bool
	subscribed          atomic.Bool
	started             atomic.Bool
	stop                <-chan struct{}
}

func (d *discoveryComponent) RequiredDependencies() []runtime.ComponentType {
	return []runtime.ComponentType{
		runtime.EventBus,      // Discovery needs EventBus for event emission
		runtime.ResourceStore, // Discovery needs Store for resource storage
	}
}

func newDiscoveryComponent() Component {
	return &discoveryComponent{
		informers:   make(map[string]Informers),
		subscribers: make([]events.Subscriber, 0),
	}
}

func (d *discoveryComponent) Type() runtime.ComponentType {
	return runtime.ResourceDiscovery
}

func (d *discoveryComponent) Order() int {
	return math.MaxInt - 2
}

func (d *discoveryComponent) Init(ctx runtime.BuilderContext) error {
	eventBusComponent, err := ctx.GetActivatedComponent(runtime.EventBus)
	if err != nil {
		return bizerror.New(bizerror.UnknownError,
			fmt.Sprintf("can not retrieve event bus from runtime in discovery, %s", err))
	}
	eventBus, ok := eventBusComponent.(events.EventBus)
	if !ok {
		return bizerror.NewAssertionError("EventBus", reflect.TypeOf(eventBusComponent).Name())
	}
	d.eventBus = eventBus
	storeComponent, err := ctx.GetActivatedComponent(runtime.ResourceStore)
	if err != nil {
		return bizerror.New(bizerror.UnknownError,
			fmt.Sprintf("can not retrieve store from runtime in discovery, %s", err))
	}
	storeRouter, ok := storeComponent.(store.Router)
	if !ok {
		return bizerror.NewAssertionError("store.Router", reflect.TypeOf(storeComponent).Name())
	}
	d.configs = ctx.Config().Discovery
	d.storeRouter = storeRouter
	if err := d.initSubscribes(storeRouter, eventBus, ctx.Config().Engine); err != nil {
		return err
	}
	if ctx.Config().Store.Type == storecfg.Memory {
		if err := d.buildInformers(d.informers, nil); err != nil {
			releaseInformers(d.informers)
			return err
		}
		return nil
	}

	// A database-backed discovery instance must participate in election.
	// Falling back to standalone mode would bypass the shared sync marker.
	dbSrc, ok := storeComponent.(leader.DBSource)
	if !ok {
		return fmt.Errorf("discovery: missing database source")
	}
	db, hasDB := dbSrc.GetDB()
	if !hasDB || db == nil {
		return fmt.Errorf("discovery: missing database for leader election")
	}
	holderID, err := leader.GenerateHolderID()
	if err != nil {
		return fmt.Errorf("discovery: generate holder ID: %w", err)
	}
	le := leader.NewLeaderElection(db, runtime.ResourceDiscovery, holderID, leader.WithSyncCheck(d.localSynced))
	if err := le.EnsureTable(); err != nil {
		return fmt.Errorf("discovery: initialize lease table: %w", err)
	}
	d.leaderElection = le
	d.needsLeaderElection = true
	logger.Infof("discovery: leader election initialized (holder: %s)", holderID)
	return nil
}

func (d *discoveryComponent) Start(_ runtime.Runtime, ch <-chan struct{}) error {
	d.stop = ch
	d.started.Store(true)
	if !d.needsLeaderElection {
		if err := d.subscribe(); err != nil {
			releaseInformers(d.informers)
			return err
		}
		runInformers(d.informers, ch)
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-ch
		cancel()
	}()
	d.leaderElection.RunLeaderElection(ctx, ch, d.startTerm, d.stopTerm)
	return nil
}

func (d *discoveryComponent) startTerm() {
	if !d.subscribed.Load() {
		if err := d.subscribe(); err != nil {
			logger.Errorf("discovery: subscribe: %v", err)
			return
		}
	}
	term := &discoveryTerm{stop: make(chan struct{}), informers: make(map[string]Informers)}
	d.active.Store(term)
	if d.leaderElection != nil {
		go d.watchExpiry(term)
	}
	// Registry initialization may block. Keep renewals independent and
	// publish each term's informers only to that term.
	go func() {
		defer func() {
			if !term.started.Load() {
				releaseInformers(term.informers)
			}
		}()
		for {
			if err := d.buildInformers(term.informers, term); err == nil {
				break
			} else {
				logger.Errorf("discovery: initialize informers: %v", err)
			}
			select {
			case <-term.stop:
				return
			case <-time.After(time.Second):
			}
		}
		select {
		case <-term.stop:
			return
		default:
		}
		runInformers(term.informers, term.stop)
		term.started.Store(true)
	}()
}

func (term *discoveryTerm) cancel() {
	term.stopOnce.Do(func() { close(term.stop) })
}

func (term *discoveryTerm) stopped() bool {
	select {
	case <-term.stop:
		return true
	default:
		return false
	}
}

// A database driver can block Renew past its deadline. Stop this term
// independently, without clearing a later term or waiting for the driver.
func (d *discoveryComponent) watchExpiry(term *discoveryTerm) {
	timer := time.NewTimer(time.Until(d.leaderElection.Deadline()))
	defer timer.Stop()
	for {
		select {
		case <-term.stop:
			return
		case <-d.stop:
			term.cancel()
			return
		case <-timer.C:
			remaining := time.Until(d.leaderElection.Deadline())
			if remaining <= 0 {
				term.cancel()
				return
			}
			timer.Reset(remaining)
		}
	}
}

func (d *discoveryComponent) stopTerm() {
	if term := d.active.Swap(nil); term != nil {
		term.cancel()
	}
}

func (d *discoveryComponent) termOptions(term *discoveryTerm) controller.Options {
	options := controller.Options{RequireInitialSync: true}
	if term == nil || d.leaderElection == nil {
		return options
	}
	active := func() bool {
		return d.active.Load() == term && !term.stopped() && d.leaderElection.IsLeader()
	}
	options.ActiveCheck = active
	options.WriteGuard = func(tx *gorm.DB) error {
		if !active() {
			return context.Canceled
		}
		if err := d.leaderElection.CheckWrite(tx); err != nil {
			return err
		}
		// The same holder may have reacquired while the row lock was pending.
		if !active() {
			return context.Canceled
		}
		return nil
	}
	return options
}

func (d *discoveryComponent) IsReady(ctx context.Context) (bool, error) {
	if !d.started.Load() {
		return false, nil
	}
	select {
	case <-d.stop:
		return false, nil
	default:
	}
	if !d.needsLeaderElection {
		return d.localSynced(), nil
	}
	// A blocked renewal may leave the old term running past expiry. Do
	// not use peer readiness until the election loop has stopped it.
	if d.active.Load() != nil || d.leaderElection.IsLeader() {
		return d.localSynced() && d.leaderElection.IsLeader(), nil
	}
	valid, err := d.leaderElection.HasSyncedPeer(ctx)
	return valid && d.active.Load() == nil && !d.leaderElection.IsLeader(), err
}

func (d *discoveryComponent) localSynced() bool {
	if !d.subscribed.Load() {
		return false
	}
	informers := d.informers
	term := d.active.Load()
	if d.needsLeaderElection {
		if term == nil || term.stopped() || !term.started.Load() {
			return false
		}
		informers = term.informers
	}
	// Mock and platform-only configurations have no informers to wait for.
	for _, group := range informers {
		for _, informer := range group {
			if !informer.HasSynced() {
				return false
			}
		}
	}
	return d.active.Load() == term
}

func (d *discoveryComponent) subscribe() error {
	for _, sub := range d.subscribers {
		if err := d.eventBus.Subscribe(sub); err != nil {
			return bizerror.Wrap(err, bizerror.EventError,
				fmt.Sprintf("subscriber %s can not subscribe resource changed events", sub.Name()))
		}
	}
	d.subscribed.Store(true)
	return nil
}

func (d *discoveryComponent) buildInformers(groups map[string]Informers, term *discoveryTerm) error {
	for _, cfg := range d.configs {
		if _, exists := groups[cfg.ID]; exists {
			continue
		}
		group, err := d.initInformers(cfg, d.storeRouter, d.eventBus, term)
		if err != nil {
			return err
		}
		groups[cfg.ID] = group
	}
	return nil
}

func runInformers(groups map[string]Informers, stop <-chan struct{}) {
	for _, group := range groups {
		for _, informer := range group {
			go informer.Run(stop)
		}
	}
}

func (d *discoveryComponent) initInformers(cfg *discovery.Config, storeRouter store.Router, eventBus events.EventBus,
	term *discoveryTerm) (Informers, error) {
	options := d.termOptions(term)
	factory, err := ListWatcherFactoryRegistry().GetListWatcherFactory(cfg.Type)
	if err != nil {
		return nil, err
	}
	lwList, err := factory.NewListWatchers(cfg)
	if err != nil {
		return nil, err
	}
	var informers = make([]controller.Informer, len(lwList))
	for i, lw := range lwList {
		resourceStore, err := storeRouter.ResourceKindRoute(lw.ResourceKind())
		if err != nil {
			for _, watcher := range lwList {
				if closer, ok := watcher.(interface{ Stop() }); ok {
					closer.Stop()
				}
			}
			return nil, fmt.Errorf("cannot find store for resource kind %s", lw.ResourceKind())
		}
		informerStore := &meshScopedStore{ResourceStore: store.GuardWrites(resourceStore, options.WriteGuard), mesh: cfg.ID}
		informer := controller.NewInformerWithOptions(lw, eventBus, informerStore, keyFunc, options)
		if closer, ok := lw.(interface{ Stop() }); ok {
			informer = &ownedInformer{Informer: informer, stop: closer.Stop}
		}
		informers[i] = informer
	}
	return informers, nil
}

// Each discovery list covers one mesh, although resource stores contain all meshes.
type meshScopedStore struct {
	store.ResourceStore
	mesh string
}

// meshKeyLister lists the keys of one mesh from the stored resources, for
// stores whose index can lag behind them.
type meshKeyLister interface {
	ListMeshKeys(mesh string) ([]string, error)
}

// ListKeys preserves the best-effort cache.Store API for callers outside
// discovery sync. Discovery's queue uses ListKeysWithError directly.
func (s *meshScopedStore) ListKeys() []string {
	keys, err := s.ListKeysWithError()
	if err == nil {
		return keys
	}
	logger.Warnf("discovery: failed to list keys of mesh %s, scanning all objects: %v", s.mesh, err)
	objects := s.List()
	keys = make([]string, 0, len(objects))
	for _, obj := range objects {
		if resource, ok := obj.(coremodel.Resource); ok && resource.ResourceMesh() == s.mesh {
			keys = append(keys, resource.ResourceKey())
		}
	}
	return keys
}

func (s *meshScopedStore) ListKeysWithError() ([]string, error) {
	if lister, ok := s.ResourceStore.(meshKeyLister); ok {
		return lister.ListMeshKeys(s.mesh)
	}
	return s.IndexKeys(index.ByMeshIndex, s.mesh)
}

func (s *meshScopedStore) GetByKey(key string) (interface{}, bool, error) {
	obj, exists, err := s.ResourceStore.GetByKey(key)
	if err != nil || !exists {
		return obj, exists, err
	}
	resource, ok := obj.(coremodel.Resource)
	if !ok {
		return nil, false, fmt.Errorf("expected Resource, got %T", obj)
	}
	if resource.ResourceMesh() != s.mesh {
		return nil, false, nil
	}
	return obj, true, nil
}

func keyFunc(obj interface{}) (string, error) {
	if r, ok := obj.(coremodel.Resource); ok {
		return r.ResourceKey(), nil
	}
	return "", bizerror.NewAssertionError("Resource", reflect.TypeOf(obj).Name())
}

func (d *discoveryComponent) initSubscribes(storeRouter store.Router, emitter events.Emitter, engineConfig *engine.Config) error {
	instanceStore, err := storeRouter.ResourceKindRoute(meshresource.InstanceKind)
	if err != nil {
		return bizerror.Wrap(err, bizerror.StoreError,
			fmt.Sprintf("can not find store for resource kind %s", meshresource.InstanceKind))
	}
	rtInstanceStore, err := storeRouter.ResourceKindRoute(meshresource.RuntimeInstanceKind)
	if err != nil {
		return bizerror.Wrap(err, bizerror.StoreError,
			fmt.Sprintf("can not find store for resource kind %s", meshresource.RuntimeInstanceKind))
	}
	rpcInstanceSub := subscriber.NewRPCInstanceEventSubscriber(instanceStore, rtInstanceStore, emitter, engineConfig)

	appStore, err := storeRouter.ResourceKindRoute(meshresource.ApplicationKind)
	if err != nil {
		return bizerror.Wrap(err, bizerror.StoreError,
			fmt.Sprintf("can not find store for resource kind %s", meshresource.ApplicationKind))
	}
	serviceStore, err := storeRouter.ResourceKindRoute(meshresource.ServiceKind)
	if err != nil {
		return bizerror.Wrap(err, bizerror.StoreError,
			fmt.Sprintf("can not find store for resource kind %s", meshresource.ServiceKind))
	}
	serviceProviderMetadataStore, err := storeRouter.ResourceKindRoute(meshresource.ServiceProviderMetadataKind)
	if err != nil {
		return bizerror.Wrap(err, bizerror.StoreError,
			fmt.Sprintf("can not find store for resource kind %s", meshresource.ServiceProviderMetadataKind))
	}
	serviceConsumerMetadataSub := subscriber.NewServiceConsumerMetadataEventSubscriber(appStore, emitter)
	serviceProviderMetadataSub := subscriber.NewServiceProviderMetadataEventSubscriber(
		appStore, serviceStore, serviceProviderMetadataStore, emitter)
	instanceSub := subscriber.NewInstanceEventSubscriber(appStore, instanceStore, emitter)
	d.subscribers = append(d.subscribers, rpcInstanceSub, serviceConsumerMetadataSub, serviceProviderMetadataSub, instanceSub)

	// if there is a nacos discovery, a NacosServiceEventSubscriber is needed
	_, hasNacosDiscovery := slice.FindBy(d.configs, func(index int, item *discovery.Config) bool {
		return item.Type == discovery.Nacos2
	})
	if hasNacosDiscovery {
		nacosServiceSub := subscriber.NewNacosServiceEventSubscriber(emitter, storeRouter)
		d.subscribers = append(d.subscribers, nacosServiceSub)
	}
	// if there is a zk discovery, a ZKMetadataEventSubscriber and ZKConfigEventSubscriber is needed
	_, hasZkDiscovery := slice.FindBy(d.configs, func(index int, item *discovery.Config) bool {
		return item.Type == discovery.Zookeeper
	})
	if hasZkDiscovery {
		zkMetadataSub := subscriber.NewZKMetadataEventSubscriber(emitter, storeRouter)
		zkConfigSub := subscriber.NewZKConfigEventSubscriber(emitter, storeRouter)
		d.subscribers = append(d.subscribers, zkMetadataSub, zkConfigSub)
	}

	// LifecycleEventSubscriber processes all LifecycleEvent resources on the EventBus,
	// enriching K8s-sourced events and writing them to the store.
	if engineConfig != nil && engineConfig.Type == engine.Kubernetes {
		k8sEventSub := subscriber.NewLifecycleEventSubscriber(storeRouter, engineConfig)
		d.subscribers = append(d.subscribers, k8sEventSub)
	}

	return nil
}
