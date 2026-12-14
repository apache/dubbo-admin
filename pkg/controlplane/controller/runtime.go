/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements. See the NOTICE file distributed with
 * this work for additional information regarding copyright ownership.
 * The ASF licenses this file to You under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with
 * the License. You may obtain a copy of the License at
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
	"log"
	"reflect"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic/dynamicinformer"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/tools/leaderelection"
	"k8s.io/client-go/tools/leaderelection/resourcelock"
	"k8s.io/client-go/util/workqueue"
)

// Only the lease holder publishes Istio resources. Admission and workload sync
// can be served by every replica. Reconciliation always starts from live state.
func (p *Platform) Run(ctx context.Context, identity string) error {
	if p.Namespace == "" || identity == "" || p.Kube == nil || p.Dynamic == nil {
		return fmt.Errorf("invalid platform runtime configuration")
	}
	lease := &resourcelock.LeaseLock{LeaseMeta: metav1.ObjectMeta{Namespace: p.Namespace, Name: controllerName},
		Client: p.Kube.CoordinationV1(), LockConfig: resourcelock.ResourceLockConfig{Identity: identity}}
	election, err := leaderelection.NewLeaderElector(leaderelection.LeaderElectionConfig{
		Lock: lease, LeaseDuration: 20 * time.Second, RenewDeadline: 12 * time.Second, RetryPeriod: 3 * time.Second,
		Callbacks: leaderelection.LeaderCallbacks{
			OnStartedLeading: p.watch,
			OnStoppedLeading: func() { log.Printf("stopped publishing for %s", p.Namespace) },
		}})
	if err != nil {
		return err
	}
	election.Run(ctx)
	if ctx.Err() == nil {
		return fmt.Errorf("lost publishing lease for %s", p.Namespace)
	}
	return ctx.Err()
}

// Heartbeats renew leases and publish diagnostics every few seconds. Neither
// requires rebuilding the namespace unless a previously expired lease revives.
func routingChanged(old, current any, now time.Time) bool {
	a, ok := old.(*unstructured.Unstructured)
	b, valid := current.(*unstructured.Unstructured)
	if !ok || !valid || a.GetUID() != b.GetUID() || a.GetDeletionTimestamp() != nil || b.GetDeletionTimestamp() != nil ||
		!reflect.DeepEqual(a.GetLabels(), b.GetLabels()) || !reflect.DeepEqual(a.GetOwnerReferences(), b.GetOwnerReferences()) {
		return true
	}
	before, err := decodeRecord(a)
	if err != nil || !before.Expires.After(now) {
		return true
	}
	after, err := decodeRecord(b)
	if err != nil || !after.Expires.After(now) {
		return true
	}
	before.Expires = after.Expires
	before.Declaration.Reports, before.Declaration.Served = nil, nil
	after.Declaration.Reports, after.Declaration.Served = nil, nil
	return !reflect.DeepEqual(before, after)
}

func (p *Platform) watch(ctx context.Context) {
	p.metrics.leader.Store(1)
	defer p.metrics.leader.Store(0)
	queue := workqueue.NewTypedRateLimitingQueue(workqueue.NewTypedItemExponentialFailureRateLimiter[string](time.Second, 30*time.Second))
	enqueue := func() { queue.AddAfter(p.Namespace, 250*time.Millisecond) }
	factory := dynamicinformer.NewFilteredDynamicSharedInformerFactory(p.Dynamic, 0, p.Namespace, nil)
	resources := []schema.GroupVersionResource{Policies, Workloads, Bindings, {Version: "v1", Resource: "pods"}, {Version: "v1", Resource: "services"},
		{Group: "discovery.k8s.io", Version: "v1", Resource: "endpointslices"}}
	for _, r := range resources {
		_, err := factory.ForResource(r).Informer().AddEventHandler(cache.ResourceEventHandlerFuncs{
			AddFunc: func(any) { enqueue() }, DeleteFunc: func(any) { enqueue() }, UpdateFunc: func(old, current any) {
				if r != Workloads || routingChanged(old, current, p.now()) {
					enqueue()
				}
			},
		})
		if err != nil {
			log.Printf("watch %s: %v", r.Resource, err)
		}
	}
	factory.Start(ctx.Done())
	defer factory.Shutdown()
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				queue.ShutDown()
				return
			case <-ticker.C:
				enqueue()
			}
		}
	}()
	enqueue()
	for {
		key, shutdown := queue.Get()
		if shutdown {
			return
		}
		err := p.ReconcileAll(ctx)
		if err != nil {
			log.Printf("service reconciliation: %v", err)
			queue.AddRateLimited(key)
		} else {
			queue.Forget(key)
		}
		queue.Done(key)
	}
}

func (p *Platform) ReconcileAll(ctx context.Context) (result error) {
	started := time.Now()
	defer func() {
		p.metrics.rounds.Add(1)
		p.metrics.elapsed.Store(time.Since(started).Nanoseconds())
		if result != nil {
			p.metrics.errors.Add(1)
		} else {
			p.metrics.success.Store(p.now().Unix())
		}
	}()
	views, err := p.Catalog(ctx)
	if err != nil {
		return err
	}
	p.metrics.observe(views)
	state, err := readInventory(ctx, p.Dynamic, p.Namespace)
	if err != nil {
		return err
	}
	var failed []error
	var written []ServiceView
	for _, v := range views {
		if v.Error != "" {
			failed = append(failed, fmt.Errorf("%s: %s", v.Binding.Name, v.Error))
			if v.identityConflict && (v.Binding.Source.Registry() != nil || v.Binding.Source.Dual != nil) {
				// A conflicting identity must never freeze the previous ServiceEntry.
				// Only remove endpoints here. Do not publish a partial plan.
				if err := p.ownedServiceTarget(v).pruneUnavailable(ctx, v, state); err != nil {
					failed = append(failed, fmt.Errorf("%s: %w", v.Binding.Name, err))
				}
			}
		} else if err := p.reconcileService(ctx, v, state); err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", v.Binding.Name, err))
		} else if p.Federation != nil {
			written = append(written, v)
		}
	}
	if p.Federation != nil {
		// Withdraw failed services immediately without expiring healthy exports.
		failed = append(failed, p.exportServices(ctx, written))
		failed = append(failed, p.importServices(ctx))
	}
	return errors.Join(failed...)
}
