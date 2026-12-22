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

package manager

import (
	"fmt"
	"reflect"

	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	"github.com/apache/dubbo-admin/pkg/core/governor"
	"github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store"
	"github.com/apache/dubbo-admin/pkg/core/store/index"
)

type ReadOnlyResourceManager interface {
	// GetByKey returns the resource with the given resource key
	GetByKey(rk model.ResourceKind, key string) (r model.Resource, exist bool, err error)
	// GetByKeys returns the resources with the given resource keys
	GetByKeys(rk model.ResourceKind, keys []string) ([]model.Resource, error)
	// ListByIndexes returns the resources with the given index conditions
	ListByIndexes(rk model.ResourceKind, indexes []index.IndexCondition) ([]model.Resource, error)
	// PageListByIndexes page list the resources with the given index conditions
	PageListByIndexes(rk model.ResourceKind, indexes []index.IndexCondition, pr model.PageReq) (*model.PageData[model.Resource], error)
}

type WriteOnlyResourceManager interface {
	// Add adds the resource
	Add(r model.Resource) error
	// Update updates the resource
	Update(r model.Resource) error
	// Upsert upserts the resource
	Upsert(r model.Resource) error
	// DeleteByKey deletes the resource with the given resource key
	DeleteByKey(rk model.ResourceKind, mesh string, key string) error
}

type ResourceManager interface {
	ReadOnlyResourceManager

	WriteOnlyResourceManager
}

// ConditionalResourceManager exposes optimistic-concurrency mutations for
// resources whose store opts into compare-and-swap semantics. It is kept
// separate from ResourceManager so existing read/write-only test doubles and
// callers do not need to implement MCP-specific operations.
type ConditionalResourceManager interface {
	CompareAndSwap(r model.Resource, expectedVersion string) error
	CompareAndDelete(r model.Resource, expectedVersion string) error
}

type CascadingResourceManager interface {
	CompareAndDeleteWithDependents(r model.Resource, expectedVersion string, dependentKind model.ResourceKind, conditions []index.IndexCondition) error
}

type DependentResourceManager interface {
	AddWithParent(parent model.Resource, child model.Resource) error
}

var _ ResourceManager = &resourcesManager{}

type resourcesManager struct {
	storeRouter    store.Router
	governorRouter governor.Router
}

func NewResourceManager(router store.Router, governorRouter governor.Router) ResourceManager {
	return &resourcesManager{
		storeRouter:    router,
		governorRouter: governorRouter,
	}
}

func (rm *resourcesManager) GetByKey(rk model.ResourceKind, key string) (r model.Resource, exist bool, err error) {
	rs, err := rm.storeRouter.ResourceKindRoute(rk)
	if err != nil {
		return nil, false, err
	}
	item, exist, err := rs.GetByKey(key)
	if err != nil {
		return nil, false, bizerror.Wrap(err, bizerror.StoreError, "resource lookup failed")
	}
	if !exist {
		return nil, false, nil
	}
	res, ok := item.(model.Resource)
	if !ok {
		return nil, false, bizerror.NewAssertionError("Resource", reflect.TypeOf(res).Name())
	}
	return res, true, nil
}

func (rm *resourcesManager) GetByKeys(rk model.ResourceKind, keys []string) ([]model.Resource, error) {
	rs, err := rm.storeRouter.ResourceKindRoute(rk)
	if err != nil {
		return nil, err
	}
	resources, err := rs.GetByKeys(keys)
	if err != nil {
		return nil, err
	}
	return resources, nil
}

func (rm *resourcesManager) ListByIndexes(rk model.ResourceKind, indexes []index.IndexCondition) ([]model.Resource, error) {
	rs, err := rm.storeRouter.ResourceKindRoute(rk)
	if err != nil {
		return nil, err
	}
	resources, err := rs.ListByIndexes(indexes)
	if err != nil {
		return nil, err
	}
	return resources, nil
}

func (rm *resourcesManager) PageListByIndexes(
	rk model.ResourceKind,
	indexes []index.IndexCondition,
	pr model.PageReq) (*model.PageData[model.Resource], error) {

	rs, err := rm.storeRouter.ResourceKindRoute(rk)
	if err != nil {
		return nil, err
	}
	pageData, err := rs.PageListByIndexes(indexes, pr)
	if err != nil {
		return nil, err
	}
	return pageData, nil
}

func (rm *resourcesManager) Add(r model.Resource) error {
	if governor.RuleResourceKinds.Contain(r.ResourceKind()) {
		rs, err := rm.governorRouter.ResourceRoute(r)
		if err != nil {
			return err
		}
		return rs.CreateRule(r)
	}
	if !store.IsVersionedResourceKind(r.ResourceKind()) {
		return bizerror.New(bizerror.InvalidArgument, "invalid resource kind")
	}
	rs, err := rm.storeRouter.ResourceRoute(r)
	if err != nil {
		return err
	}
	return rs.Add(r)
}

func (rm *resourcesManager) Update(r model.Resource) error {
	if !governor.RuleResourceKinds.Contain(r.ResourceKind()) {
		return bizerror.New(bizerror.InvalidArgument, "invalid resource kind")
	}
	rs, err := rm.governorRouter.ResourceRoute(r)
	if err != nil {
		return err
	}
	return rs.UpdateRule(r)
}

func (rm *resourcesManager) Upsert(r model.Resource) error {
	if !governor.RuleResourceKinds.Contain(r.ResourceKind()) {
		return bizerror.New(bizerror.InvalidArgument, "invalid resource kind")
	}
	if _, exists, _ := rm.GetByKey(r.ResourceKind(), r.ResourceKey()); exists {
		return rm.Update(r)
	} else {
		return rm.Add(r)
	}
}

func (rm *resourcesManager) DeleteByKey(rk model.ResourceKind, mesh string, key string) error {
	if !governor.RuleResourceKinds.Contain(rk) {
		return bizerror.New(bizerror.InvalidArgument, "invalid resource kind")
	}
	gov, err := rm.governorRouter.ResourceMeshRoute(mesh)
	if err != nil {
		return err
	}
	r, exists, err := rm.GetByKey(rk, key)
	if err != nil {
		return fmt.Errorf("failed to get resource %s: %s", key, err)
	}
	if !exists {
		return fmt.Errorf("%s %s does not exist", rk, key)
	}
	return gov.DeleteRule(r)
}

func (rm *resourcesManager) ValidateUpdateSize(r store.VersionedResource) error {
	rs, err := rm.storeRouter.ResourceRoute(r)
	if err != nil {
		return err
	}
	if validator, ok := rs.(store.UpdateSizeValidator); ok {
		return validator.ValidateUpdateSize(r)
	}
	return nil
}

func (rm *resourcesManager) CompareAndSwap(r model.Resource, expectedVersion string) error {
	if !store.IsVersionedResourceKind(r.ResourceKind()) {
		return bizerror.New(bizerror.InvalidArgument, "resource does not support conditional mutations")
	}
	rs, err := rm.storeRouter.ResourceRoute(r)
	if err != nil {
		return err
	}
	conditional, ok := rs.(store.ConditionalResourceStore)
	if !ok {
		return fmt.Errorf("resource store for %s does not support conditional mutations", r.ResourceKind())
	}
	return conditional.CompareAndSwap(r, expectedVersion)
}

func (rm *resourcesManager) CompareAndDelete(r model.Resource, expectedVersion string) error {
	if !store.IsVersionedResourceKind(r.ResourceKind()) {
		return bizerror.New(bizerror.InvalidArgument, "resource does not support conditional mutations")
	}
	rs, err := rm.storeRouter.ResourceRoute(r)
	if err != nil {
		return err
	}
	conditional, ok := rs.(store.ConditionalResourceStore)
	if !ok {
		return fmt.Errorf("resource store for %s does not support conditional mutations", r.ResourceKind())
	}
	return conditional.CompareAndDelete(r, expectedVersion)
}

func (rm *resourcesManager) CompareAndDeleteWithDependents(r model.Resource, expectedVersion string, dependentKind model.ResourceKind, conditions []index.IndexCondition) error {
	if !store.IsVersionedResourceKind(r.ResourceKind()) || !store.IsVersionedResourceKind(dependentKind) {
		return bizerror.New(bizerror.InvalidArgument, "resources do not support cascading conditional mutations")
	}
	parent, err := rm.storeRouter.ResourceRoute(r)
	if err != nil {
		return err
	}
	dependents, err := rm.storeRouter.ResourceKindRoute(dependentKind)
	if err != nil {
		return err
	}
	cascading, ok := parent.(store.CascadingResourceStore)
	if !ok {
		return fmt.Errorf("resource store for %s does not support cascading mutations", r.ResourceKind())
	}
	return cascading.CompareAndDeleteWithDependents(r, expectedVersion, dependents, conditions)
}

func (rm *resourcesManager) AddWithParent(parent model.Resource, child model.Resource) error {
	parentStore, err := rm.storeRouter.ResourceRoute(parent)
	if err != nil {
		return err
	}
	childStore, err := rm.storeRouter.ResourceRoute(child)
	if err != nil {
		return err
	}
	dependent, ok := childStore.(store.DependentResourceStore)
	if !ok {
		return fmt.Errorf("resource store for %s does not support dependent creation", child.ResourceKind())
	}
	return dependent.AddWithParent(parent, parentStore, child)
}
