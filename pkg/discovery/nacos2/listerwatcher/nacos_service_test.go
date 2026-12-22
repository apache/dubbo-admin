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

package listerwatcher

import (
	"errors"
	"testing"
	"time"

	"github.com/nacos-group/nacos-sdk-go/v2/model"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/apache/dubbo-admin/pkg/config/discovery"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
)

type pollingNaming struct {
	groupProbe
	names        []string
	broken       string
	listErr      error
	subs         map[string]*vo.SubscribeParam
	beforeList   func()
	beforeReturn func()
}

func (n *pollingNaming) GetAllServicesInfo(vo.GetAllServiceInfoParam) (model.ServiceList, error) {
	if n.beforeList != nil {
		n.beforeList()
	}
	return model.ServiceList{Count: int64(len(n.names)), Doms: n.names}, n.listErr
}
func (n *pollingNaming) GetService(p vo.GetServiceParam) (model.Service, error) {
	if n.beforeReturn != nil {
		n.beforeReturn()
	}
	if p.ServiceName == n.broken {
		return model.Service{}, errors.New("service unavailable")
	}
	return model.Service{}, nil
}
func (n *pollingNaming) Subscribe(p *vo.SubscribeParam) error {
	n.subs[p.ServiceName] = p
	return nil
}
func (n *pollingNaming) Unsubscribe(p *vo.SubscribeParam) error {
	if n.subs[p.ServiceName] != p {
		return errors.New("different Nacos callback")
	}
	delete(n.subs, p.ServiceName)
	return nil
}

func TestServicePollIsolatesFailuresAndRemovesOnlyMissingSubscriptions(t *testing.T) {
	naming := &pollingNaming{names: []string{"broken", "before-watch"}, broken: "broken", subs: make(map[string]*vo.SubscribeParam)}
	lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh"}, naming)
	lw.resultChan = make(chan watch.Event, 10)
	list, err := lw.List(metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, list.(*meshresource.NacosServiceResourceList).Items, 1)
	naming.names = []string{"broken", "old"}
	require.ErrorContains(t, lw.fetchAndProcessService(), "service unavailable")
	require.Len(t, lw.resultChan, 2)
	require.Equal(t, "old", (<-lw.resultChan).Object.(*meshresource.NacosServiceResource).Name)
	removed := <-lw.resultChan
	require.Equal(t, watch.Deleted, removed.Type)
	require.Equal(t, "before-watch", removed.Object.(*meshresource.NacosServiceResource).Name)
	late := naming.subs["old"].SubscribeCallback
	naming.names = []string{"broken", "new"}
	naming.listErr = errors.New("incomplete listing")
	require.ErrorContains(t, lw.fetchAndProcessService(), "incomplete")
	require.Contains(t, naming.subs, "old")
	require.Empty(t, lw.resultChan)

	naming.listErr = nil
	require.ErrorContains(t, lw.fetchAndProcessService(), "service unavailable")
	require.Contains(t, naming.subs, "new")
	require.NotContains(t, naming.subs, "old")
	late(nil, nil)
	require.Len(t, lw.resultChan, 2)
	require.Equal(t, "new", (<-lw.resultChan).Object.(*meshresource.NacosServiceResource).Name)
	require.Equal(t, watch.Deleted, (<-lw.resultChan).Type)
	naming.broken = ""
	require.NoError(t, lw.fetchAndProcessService())
	require.Len(t, lw.resultChan, 1)
	require.Equal(t, "broken", (<-lw.resultChan).Object.(*meshresource.NacosServiceResource).Name)
	require.NoError(t, lw.fetchAndProcessService())
	require.Empty(t, lw.resultChan, "unchanged snapshots must not trigger a store write")
}

type slowNaming struct {
	groupProbe
	started chan struct{}
	release chan struct{}
}

func (n *slowNaming) GetService(p vo.GetServiceParam) (model.Service, error) {
	n.started <- struct{}{}
	<-n.release
	return model.Service{}, nil
}
func (*slowNaming) CloseClient() {}

func TestSlowNacosPollDoesNotOverlap(t *testing.T) {
	naming := &slowNaming{started: make(chan struct{}, 4), release: make(chan struct{})}
	lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh", Properties: discovery.Properties{ServiceWatchPeriod: 1}}, naming)
	require.NoError(t, lw.subscribeService("orders"))
	_, err := lw.Watch(metav1.ListOptions{})
	require.NoError(t, err)
	defer lw.Stop()
	defer close(naming.release)
	select {
	case <-naming.started:
	case <-time.After(3 * time.Second):
		t.Fatal("poll did not start")
	}
	select {
	case <-naming.started:
		t.Fatal("another poll entered while GetService was blocked")
	case <-time.After(1200 * time.Millisecond):
	}
}

func TestNamingPollDoesNotUndoNewerCallback(t *testing.T) {
	naming := &pollingNaming{names: []string{"orders"}, subs: map[string]*vo.SubscribeParam{}}
	lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh"}, naming)
	lw.resultChan = make(chan watch.Event, 10)
	require.NoError(t, lw.fetchAndProcessService())
	require.Len(t, lw.resultChan, 1)
	<-lw.resultChan
	naming.beforeReturn = func() { naming.subs["orders"].SubscribeCallback([]model.Instance{{Ip: "127.0.0.1", Port: 20880}}, nil) }
	require.NoError(t, lw.fetchAndProcessService())
	require.Len(t, lw.resultChan, 1)
	require.Len(t, (<-lw.resultChan).Object.(*meshresource.NacosServiceResource).Spec.Instances, 1)

	naming.names = nil
	naming.beforeList = naming.beforeReturn
	require.NoError(t, lw.fetchAndProcessService())
	require.Contains(t, naming.subs, "orders")
	require.Len(t, lw.resultChan, 1)
	require.Equal(t, watch.Modified, (<-lw.resultChan).Type)
}

type failingSubscription struct{ pollingNaming }

func (n *failingSubscription) Subscribe(p *vo.SubscribeParam) error {
	n.subs[p.ServiceName] = p
	p.SubscribeCallback([]model.Instance{{Ip: "10.0.0.1", Port: 20880}}, nil)
	return errors.New("subscribe failed")
}

func TestFailedSubscriptionCleansUpEarlyPush(t *testing.T) {
	naming := &failingSubscription{pollingNaming{names: []string{"orders"}, subs: map[string]*vo.SubscribeParam{}}}
	lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh"}, naming)
	lw.resultChan = make(chan watch.Event, 2)
	require.ErrorContains(t, lw.fetchAndProcessService(), "subscribe failed")
	require.Empty(t, naming.subs)
	require.Len(t, lw.resultChan, 1)
	pushed := <-lw.resultChan
	naming.names = nil
	require.NoError(t, lw.fetchAndProcessService())
	require.Len(t, lw.resultChan, 1)
	require.Equal(t, watch.Event{Type: watch.Deleted, Object: pushed.Object}, <-lw.resultChan)
}

type shortNamingPage struct{ pollingNaming }

func (n *shortNamingPage) GetAllServicesInfo(vo.GetAllServiceInfoParam) (model.ServiceList, error) {
	return model.ServiceList{Count: 1, Doms: n.names}, nil
}

func TestNamingIncompletePageKeepsSubscription(t *testing.T) {
	naming := &shortNamingPage{pollingNaming{names: []string{"orders"}, subs: map[string]*vo.SubscribeParam{}}}
	lw := NewNacosServiceListerWatcher(&discovery.Config{ID: "mesh"}, naming)
	lw.resultChan = make(chan watch.Event, 2)
	require.NoError(t, lw.fetchAndProcessService())
	require.Len(t, lw.resultChan, 1)
	<-lw.resultChan
	naming.names = nil
	require.Error(t, lw.fetchAndProcessService())
	require.Empty(t, lw.resultChan)
	require.Contains(t, naming.subs, "orders")
	_, err := lw.List(metav1.ListOptions{})
	require.Error(t, err)
}
