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

package repository

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	"github.com/apache/dubbo-admin/pkg/core/manager"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store"
	"github.com/apache/dubbo-admin/pkg/core/store/index"
	"github.com/apache/dubbo-admin/pkg/mcp/business"
)

// Servers persists the editable Draft and effective Published snapshot as one
// CAS-protected aggregate. Contract validation is supplied by the caller.
type Servers struct {
	resources   manager.ResourceManager
	conditional manager.ConditionalResourceManager
	cascading   manager.CascadingResourceManager
}

func NewServers(resources manager.ResourceManager) (*Servers, error) {
	conditional, ok := resources.(manager.ConditionalResourceManager)
	if !ok {
		return nil, fmt.Errorf("resource manager does not support conditional mutations")
	}
	cascading, ok := resources.(manager.CascadingResourceManager)
	if !ok {
		return nil, fmt.Errorf("resource manager does not support cascading deletion")
	}
	return &Servers{resources: resources, conditional: conditional, cascading: cascading}, nil
}

func (r *Servers) Create(mesh, name string, draft *meshproto.MCPServerSnapshot) (*meshresource.MCPServerResource, error) {
	if mesh == "" || name == "" || draft == nil {
		return nil, fmt.Errorf("mesh, name and draft are required")
	}
	if err := business.ValidateServerName(name); err != nil {
		return nil, err
	}
	server := meshresource.NewMCPServerResourceWithAttributes(name, mesh)
	server.Spec.Draft = proto.Clone(draft).(*meshproto.MCPServerSnapshot)
	if err := r.resources.Add(server); err != nil {
		return nil, err
	}
	return server, nil
}

func ListServers(resources manager.ResourceManager, mesh string) ([]*meshresource.MCPServerResource, error) {
	servers, err := manager.ListByIndexes[*meshresource.MCPServerResource](resources, meshresource.MCPServerKind,
		[]index.IndexCondition{{IndexName: index.ByMeshIndex, Value: mesh, Operator: index.Equals}})
	// A case-insensitive SQL collation can return other meshes.
	return slices.DeleteFunc(servers, func(s *meshresource.MCPServerResource) bool { return s.Mesh != mesh }), err
}

// ListToolProviders reads one snapshot for all bindings. Narrow it by service
// when possible. Bindings spanning services share a single mesh lookup.
func ListToolProviders(resources manager.ResourceManager, mesh string, tools []*meshproto.MCPToolBinding) ([]*meshresource.ServiceProviderMetadataResource, error) {
	if len(tools) == 0 {
		return nil, nil
	}
	conditions := []index.IndexCondition{{IndexName: index.ByMeshIndex, Value: mesh, Operator: index.Equals}}
	name := tools[0].GetOperation().GetServiceName()
	if name != "" && !slices.ContainsFunc(tools[1:], func(tool *meshproto.MCPToolBinding) bool {
		return tool.GetOperation().GetServiceName() != name
	}) {
		conditions = append(conditions, index.IndexCondition{IndexName: index.ByServiceProviderServiceName, Value: name, Operator: index.Equals})
	}
	return manager.ListByIndexes[*meshresource.ServiceProviderMetadataResource](resources, meshresource.ServiceProviderMetadataKind, conditions)
}

// GetServer returns the versioned parent observed by the caller.
func GetServer(resources manager.ResourceManager, mesh, name string) (*meshresource.MCPServerResource, error) {
	if strings.TrimSpace(mesh) == "" {
		return nil, bizerror.New(bizerror.InvalidArgument, "mesh is required")
	}
	server, exists, err := manager.GetByKey[*meshresource.MCPServerResource](
		resources, meshresource.MCPServerKind, coremodel.BuildResourceKey(mesh, name))
	if err != nil {
		return nil, err
	}
	if !exists || server.Mesh != mesh || server.Name != name {
		return nil, bizerror.New(bizerror.NotFoundError, fmt.Sprintf("MCP server %q not found", name))
	}
	return server, nil
}

// GetServerForUpdate rejects stale requests before looking at the latest
// draft or reading provider metadata. The final write still requires CAS.
func GetServerForUpdate(resources manager.ResourceManager, mesh, name, expectedVersion string) (*meshresource.MCPServerResource, error) {
	server, err := GetServer(resources, mesh, name)
	if err != nil {
		return nil, err
	}
	if _, err := store.CheckVersion(server, expectedVersion); err != nil {
		return nil, err
	}
	return server, nil
}

// SaveDraft commits a nested tool edit against the observed Server.
func (r *Servers) SaveDraft(server *meshresource.MCPServerResource, expectedVersion string, draft *meshproto.MCPServerSnapshot) (*meshresource.MCPServerResource, error) {
	if server == nil || server.Spec == nil || draft == nil {
		return nil, fmt.Errorf("server and draft are required")
	}
	updated := server.DeepCopyObject().(*meshresource.MCPServerResource)
	updated.Spec.Draft = proto.Clone(draft).(*meshproto.MCPServerSnapshot)
	if err := r.conditional.CompareAndSwap(updated, expectedVersion); err != nil {
		return nil, err
	}
	return updated, nil
}

// Publish validates a copy of the current Draft and replaces the complete
// Published snapshot in one conditional write. The validator may add compiled
// schema fields to the copy; a failure leaves the stored resource untouched.
func (r *Servers) Publish(mesh, name, expectedVersion string, validate func(*meshproto.MCPServerSnapshot) error) (*meshresource.MCPServerResource, error) {
	if validate == nil {
		return nil, fmt.Errorf("publish validator is required")
	}
	server, err := GetServerForUpdate(r.resources, mesh, name, expectedVersion)
	if err != nil {
		return nil, err
	}
	if server.Spec == nil || server.Spec.Draft == nil {
		return nil, bizerror.New(bizerror.InvalidArgument, "server draft is required")
	}
	snapshot := proto.Clone(server.Spec.Draft).(*meshproto.MCPServerSnapshot)
	if err := validate(snapshot); err != nil {
		return nil, err
	}
	updated := publication(server, snapshot)
	if err := r.conditional.CompareAndSwap(updated, expectedVersion); err != nil {
		return nil, err
	}
	return updated, nil
}

// ValidatePublicationSize includes the draft and the newly compiled snapshot.
func ValidatePublicationSize(resources manager.ResourceManager, server *meshresource.MCPServerResource, snapshot *meshproto.MCPServerSnapshot) error {
	if validator, ok := resources.(store.UpdateSizeValidator); ok {
		return validator.ValidateUpdateSize(publication(server, snapshot))
	}
	return nil
}

func publication(server *meshresource.MCPServerResource, snapshot *meshproto.MCPServerSnapshot) *meshresource.MCPServerResource {
	updated := server.DeepCopyObject().(*meshresource.MCPServerResource)
	var revision int64 = 1
	if updated.Spec.Published != nil {
		revision = updated.Spec.Published.Revision + 1
	}
	// Use a fixed-width RFC3339 timestamp so a size check and the actual
	// publish always reserve the same number of bytes.
	updated.Spec.Published = &meshproto.MCPPublishedSnapshot{
		Revision:    revision,
		PublishedAt: time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z"),
		Snapshot:    snapshot,
	}
	return updated
}

func (r *Servers) Delete(mesh, name, expectedVersion string) error {
	server := meshresource.NewMCPServerResourceWithAttributes(name, mesh)
	return r.cascading.CompareAndDeleteWithDependents(server, expectedVersion, meshresource.MCPCredentialKind, []index.IndexCondition{
		{IndexName: index.ByMeshIndex, Value: mesh, Operator: index.Equals},
		{IndexName: index.ByMCPCredentialServerID, Value: name, Operator: index.Equals},
	})
}
