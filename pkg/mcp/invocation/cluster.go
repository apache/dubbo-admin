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

package invocation

import (
	"context"
	"errors"
	"math"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"dubbo.apache.org/dubbo-go/v3/cluster/cluster"
	"dubbo.apache.org/dubbo-go/v3/cluster/directory"
	"dubbo.apache.org/dubbo-go/v3/cluster/router"
	"dubbo.apache.org/dubbo-go/v3/common"
	"dubbo.apache.org/dubbo-go/v3/common/constant"
	"dubbo.apache.org/dubbo-go/v3/common/extension"
	"dubbo.apache.org/dubbo-go/v3/protocol/base"
	"dubbo.apache.org/dubbo-go/v3/protocol/result"
	"dubbo.apache.org/dubbo-go/v3/registry"

	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
)

const safeClusterName = "mcp-single-attempt"

const referenceReadyAttribute = "mcp-invocation-reference-ready"

var errUnsafeGovernance = errors.New("governance cannot guarantee a single RPC attempt")

func init() {
	extension.SetCluster(safeClusterName, func() cluster.Cluster { return safeCluster{} })
	extension.SetRouterFactory(referenceReadyAttribute, func() router.PriorityRouterFactory { return referenceReadyFactory{} })
}

type referenceReadyFactory struct{}

func (referenceReadyFactory) NewPriorityRouter(url *common.URL) (router.PriorityRouter, error) {
	if url == nil || url.SubURL == nil || url.SubURL.GetParam(constant.ClusterKey, "") != safeClusterName {
		return nil, nil
	}
	ready := &referenceReadyRouter{url: url, done: make(chan struct{})}
	url.SetAttribute(referenceReadyAttribute, ready)
	return ready, nil
}

// Registry subscriptions can publish the first candidates after Refer returns.
// Observe the SDK's directory update without polling or routing a call twice.
type referenceReadyRouter struct {
	url  *common.URL
	done chan struct{}
	once sync.Once
	mu   sync.RWMutex
}

func (r *referenceReadyRouter) URL() *common.URL { return r.url }
func (*referenceReadyRouter) Priority() int64    { return math.MaxInt64 }
func (*referenceReadyRouter) Route(invokers []base.Invoker, _ *common.URL, _ base.Invocation) []base.Invoker {
	return invokers
}

func (r *referenceReadyRouter) Notify(invokers []base.Invoker) {
	if len(invokers) > 0 {
		r.once.Do(func() { close(r.done) })
	}
}

type safeCluster struct{}

func referenceRouter(dir directory.Directory) *referenceReadyRouter {
	if dir == nil || dir.GetURL() == nil {
		return nil
	}
	value, _ := dir.GetURL().GetAttribute(referenceReadyAttribute)
	ready, _ := value.(*referenceReadyRouter)
	return ready
}

// Both native interface registries call Notify for incremental updates.
// The application adapter sends complete snapshots through NotifyAll.
type interfaceRegistry struct{ registry.Registry }

func (r interfaceRegistry) Subscribe(url *common.URL, listener registry.NotifyListener) error {
	return r.Registry.Subscribe(url, protectDirectory(listener))
}

type directoryListener struct {
	registry.NotifyListener
	mu *sync.RWMutex
}

func protectDirectory(listener registry.NotifyListener) registry.NotifyListener {
	dir, _ := listener.(directory.Directory)
	if ready := referenceRouter(dir); ready != nil {
		return directoryListener{listener, &ready.mu}
	}
	return listener
}

func (l directoryListener) Notify(event *registry.ServiceEvent) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.NotifyListener.Notify(event)
}

func (l directoryListener) NotifyAll(events []*registry.ServiceEvent, done func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.NotifyListener.NotifyAll(events, done)
}

func (safeCluster) Join(dir directory.Directory) base.Invoker {
	return &safeInvoker{dir: dir, ready: referenceRouter(dir)}
}

type safeInvoker struct {
	dir   directory.Directory
	ready *referenceReadyRouter
}

type dispatchStateKey struct{}

const (
	awaitingDispatch uint32 = iota
	dispatchStarted
	dispatchCanceled
)

func (s *safeInvoker) GetURL() *common.URL { return s.dir.GetURL() }
func (s *safeInvoker) Destroy()            { s.dir.Destroy() }

func (s *safeInvoker) IsAvailable() bool {
	if s.ready != nil {
		s.ready.mu.RLock()
		defer s.ready.mu.RUnlock()
	}
	return s.dir.IsAvailable()
}

func (s *safeInvoker) Invoke(ctx context.Context, invocation base.Invocation) result.Result {
	if s.ready != nil {
		select {
		case <-s.ready.done:
		case <-ctx.Done():
			return &result.RPCResult{Err: ctx.Err()}
		}
		// Route reads the SDK directory without synchronization. A directory
		// update also destroys retired invokers, whose URLs the response
		// filters still need. Pin this reference through Invoke, after readiness.
		s.ready.mu.RLock()
		defer s.ready.mu.RUnlock()
		if err := ctx.Err(); err != nil {
			return &result.RPCResult{Err: err}
		}
	}
	url := s.dir.GetURL()
	if url == nil || url.SubURL == nil || !safeURL(url.SubURL, invocation.ActualMethodName()) {
		return &result.RPCResult{Err: errUnsafeGovernance}
	}
	// Directory.List uses the SDK router chain. Check every candidate, because
	// its load balancer may choose any one of them after this preflight.
	routed := s.dir.List(invocation)
	// The SDK can retain disabled registrations in its shared directory.
	// Never modify its slice or let those addresses reach the load balancer.
	candidates := make([]base.Invoker, 0, len(routed))
	for _, candidate := range routed {
		if candidate == nil {
			return &result.RPCResult{Err: errUnsafeGovernance}
		}
		provider := candidate.GetURL()
		if provider == nil {
			return &result.RPCResult{Err: errUnsafeGovernance}
		}
		if !meshresource.ProviderEnabled(provider.GetParam(constant.EnabledKey, ""), provider.GetParam("disabled", ""), provider.GetParam(constant.WeightKey, "")) {
			continue
		}
		if !safeURL(provider, invocation.ActualMethodName()) {
			return &result.RPCResult{Err: errUnsafeGovernance}
		}
		candidates = append(candidates, candidate)
	}
	if len(candidates) == 0 {
		return &result.RPCResult{Err: errNoProvider}
	}
	// Use dubbo-go's load balancer directly. Cluster interceptors can wrap
	// failfast with another dispatch, so the selected Provider is invoked once.
	// The SDK panics on unknown extensions. Match its method-over-service
	// precedence before resolving the strategy.
	first := candidates[0].GetURL()
	name := first.GetMethodParam(invocation.ActualMethodName(), constant.LoadbalanceKey, first.GetParam(constant.LoadbalanceKey, constant.DefaultLoadBalance))
	if !slices.Contains(extension.GetAllLoadbalanceNames(), name) {
		return &result.RPCResult{Err: errUnsafeGovernance}
	}
	loadBalance := extension.GetLoadbalance(name)
	selected := loadBalance.Select(candidates, invocation)
	if selected == nil || !selected.IsAvailable() {
		return &result.RPCResult{Err: errNoProvider}
	}
	providerURL := selected.GetURL()
	if !slices.Contains(candidates, selected) || !safeURL(providerURL, invocation.ActualMethodName()) {
		return &result.RPCResult{Err: errUnsafeGovernance}
	}
	if providerURL.Protocol == constant.TriProtocol && invocation.MethodName() == constant.Generic && len(invocation.Arguments()) == 3 {
		if _, ok := invocation.GetAttribute(constant.CallTypeKey); !ok {
			// A Java Provider can advertise generic=false, causing the SDK's
			// generic filter to skip preparing the Triple unary request.
			invocation.SetAttribute(constant.CallTypeKey, constant.CallUnary)
			invocation.SetAttachment(constant.GenericKey, constant.GenericSerializationDefault)
			raw := append(append([]any(nil), invocation.Arguments()...), invocation.Reply())
			invocation = genericTripleInvocation{Invocation: invocation, raw: raw}
		}
	}
	if err := ctx.Err(); err != nil {
		return &result.RPCResult{Err: err}
	}
	// Classic Dubbo reads the invocation attachment, not the Go deadline.
	if providerURL.Protocol == constant.DubboProtocol {
		if deadline, ok := ctx.Deadline(); ok {
			timeout := time.Until(deadline)
			if timeout <= 0 {
				return &result.RPCResult{Err: context.DeadlineExceeded}
			}
			methodTimeout := providerURL.GetMethodParam(invocation.ActualMethodName(), constant.TimeoutKey, "")
			if limit, err := time.ParseDuration(invocation.GetAttachmentWithDefaultValue(constant.TimeoutKey, methodTimeout)); err == nil && limit > 0 {
				timeout = min(timeout, limit)
			}
			invocation.SetAttachment(constant.TimeoutKey, timeout.String())
		}
	}
	if dispatch, ok := ctx.Value(dispatchStateKey{}).(*atomic.Uint32); ok && !dispatch.CompareAndSwap(awaitingDispatch, dispatchStarted) {
		return &result.RPCResult{Err: context.Canceled}
	}
	return selected.Invoke(ctx, invocation)
}

type genericTripleInvocation struct {
	base.Invocation
	raw []any
}

func (i genericTripleInvocation) ParameterRawValues() []any { return i.raw }

func safeURL(url *common.URL, method string) bool {
	if url == nil {
		return false
	}
	cluster := url.GetParam(constant.ClusterKey, "")
	if cluster != safeClusterName && cluster != constant.ClusterKeyFailfast {
		return false
	}
	methodCluster := url.GetMethodParam(method, constant.ClusterKey, "")
	if methodCluster != "" && methodCluster != safeClusterName && methodCluster != constant.ClusterKeyFailfast {
		return false
	}
	for _, value := range []string{
		url.GetParam(constant.RetriesKey, ""),
		url.GetParam("methods."+method+"."+constant.RetriesKey, ""),
	} {
		if value == "" {
			continue
		}
		count, err := strconv.Atoi(value)
		if err != nil || count != 0 {
			return false
		}
	}
	return true
}
