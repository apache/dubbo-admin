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

package store

import (
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/types"
	. "k8s.io/client-go/tools/cache"

	"github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/runtime"
	"github.com/apache/dubbo-admin/pkg/core/store/index"
)

// ResourceStore defines the interface for the persistance of a resource
// ResourceStore expanded the interface of cache.Indexer and cache.Store
type ResourceStore interface {
	Indexer
	// GetByKeys get resources by keys, return list of resource.
	// if a resource of specified key doesn't exist in the store, resource list will not include it
	GetByKeys(keys []string) ([]model.Resource, error)
	// ListByIndexes list resources by index conditions
	ListByIndexes(indexes []index.IndexCondition) ([]model.Resource, error)
	// PageListByIndexes list resources by index conditions pageable
	PageListByIndexes(indexes []index.IndexCondition, pq model.PageReq) (*model.PageData[model.Resource], error)
}

// ManagedResourceStore includes both functional interfaces and lifecycle interfaces
// If there is a new type of ResourceStore, it should implement this interface
type ManagedResourceStore interface {
	runtime.Lifecycle
	ResourceStore
}

// VersionedResource is implemented by resources that opt into optimistic
// concurrency. Existing resources keep their current store semantics.
type VersionedResource interface {
	model.Resource
	SetUID(types.UID)
	SetResourceVersion(string)
	SupportsConditionalMutations() bool
}

// ConditionalResourceStore is an optional store capability for resources that
// require atomic compare-and-swap mutations.
type ConditionalResourceStore interface {
	CompareAndSwap(obj model.Resource, expectedVersion string) error
	CompareAndDelete(obj model.Resource, expectedVersion string) error
}

// UpdateSizeValidator checks the encoded size of a prospective update on
// backends with bounded storage. Writes always enforce the limit themselves.
type UpdateSizeValidator interface {
	ValidateUpdateSize(r VersionedResource) error
}

// CascadingResourceStore removes a versioned parent and its indexed dependent
// resources as one store mutation. Both stores must use the same backend.
type CascadingResourceStore interface {
	CompareAndDeleteWithDependents(obj model.Resource, expectedVersion string, dependents ResourceStore, conditions []index.IndexCondition) error
}

// DependentResourceStore checks the observed parent version atomically with
// child creation. A replacement with the same key cannot inherit a pending write.
type DependentResourceStore interface {
	AddWithParent(parent model.Resource, parentStore ResourceStore, child model.Resource) error
}

func IsVersionedResourceKind(kind model.ResourceKind) bool {
	newResource, err := model.ResourceSchemaRegistry().NewResourceFunc(kind)
	if err != nil {
		return false
	}
	_, ok := newResource().(VersionedResource)
	return ok
}

func PrepareInitialVersion(resource model.Resource) error {
	versioned, ok := resource.(VersionedResource)
	if !ok {
		return nil
	}
	if resource.ResourceMeta().ResourceVersion != "" {
		return &PreconditionError{Reason: "resourceVersion must be empty when creating a resource"}
	}
	SetVersion(versioned, types.UID(uuid.NewString()), 1)
	return nil
}

// SetVersion includes the creation UID so a reused key and revision cannot
// match an old token. Existing UID-less rows keep their numeric versions.
func SetVersion(resource VersionedResource, uid types.UID, revision uint64) {
	token := strconv.FormatUint(revision, 10)
	if uid != "" {
		token = string(uid) + "." + token
	}
	resource.SetUID(uid)
	resource.SetResourceVersion(token)
}

// CopyVersion returns the committed metadata to the caller only after a write succeeds.
func CopyVersion(dst VersionedResource, src model.Resource) {
	meta := src.ResourceMeta()
	dst.SetUID(meta.UID)
	dst.SetResourceVersion(meta.ResourceVersion)
}

// CheckVersion verifies the opaque token and returns the current revision.
func CheckVersion(current model.Resource, expectedVersion string) (uint64, error) {
	if _, ok := current.(VersionedResource); !ok {
		return 0, &PreconditionError{Reason: "resource does not support conditional mutations"}
	}
	meta := current.ResourceMeta()
	if meta.ResourceVersion != expectedVersion {
		return 0, ErrorResourceConflict(current.ResourceKind().ToString(), meta.Name, current.ResourceMesh())
	}
	revision := expectedVersion
	if meta.UID != "" {
		revision = strings.TrimPrefix(revision, string(meta.UID)+".")
	}
	n, err := strconv.ParseUint(revision, 10, 64)
	if err != nil || n == 0 || n == ^uint64(0) {
		return 0, &PreconditionError{Reason: "invalid resourceVersion"}
	}
	return n, nil
}

type ResourceConflictError struct {
	rType string
	name  string
	mesh  string
	msg   string
}

func (e *ResourceConflictError) Error() string {
	return fmt.Sprintf("%s: type=%q name=%q mesh=%q", e.msg, e.rType, e.name, e.mesh)
}

func (e *ResourceConflictError) Is(err error) bool {
	return reflect.TypeOf(e) == reflect.TypeOf(err)
}

func ErrorResourceAlreadyExists(rt, name, mesh string) error {
	return &ResourceConflictError{msg: "resource already exists", rType: rt, name: name, mesh: mesh}
}

func ErrorResourceConflict(rt, name, mesh string) error {
	return &ResourceConflictError{msg: "resource conflict", rType: rt, name: name, mesh: mesh}
}

func ErrorResourceNotFound(rt, name, mesh string) error {
	return fmt.Errorf("resource not found: type=%q name=%q mesh=%q", rt, name, mesh)
}

var (
	ErrorInvalidOffset = errors.New("invalid offset")
)

func IsResourceNotFound(err error) bool {
	return err != nil && strings.HasPrefix(err.Error(), "Resource not found")
}

type PreconditionError struct {
	Reason string
}

func (a *PreconditionError) Error() string {
	return a.Reason
}

func (a *PreconditionError) Is(err error) bool {
	return reflect.TypeOf(a) == reflect.TypeOf(err)
}

func PreconditionFormatError(reason string) *PreconditionError {
	return &PreconditionError{Reason: "invalid format: " + reason}
}
