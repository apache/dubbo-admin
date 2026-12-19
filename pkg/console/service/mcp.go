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

package service

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	consolectx "github.com/apache/dubbo-admin/pkg/console/context"
	"github.com/apache/dubbo-admin/pkg/console/model"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/mcp/availability"
	"github.com/apache/dubbo-admin/pkg/mcp/business"
	"github.com/apache/dubbo-admin/pkg/mcp/repository"
)

func ListMCPServers(ctx consolectx.Context, mesh string) ([]*meshresource.MCPServerResource, error) {
	if err := requireMCPMesh(mesh); err != nil {
		return nil, err
	}
	return repository.ListServers(ctx.ResourceManager(), mesh)
}

func GetMCPServerInMesh(ctx consolectx.Context, mesh, serverID string) (*meshresource.MCPServerResource, error) {
	return repository.GetServer(ctx.ResourceManager(), mesh, serverID)
}

func DeleteMCPServer(ctx consolectx.Context, mesh, serverID, expectedVersion string) error {
	if strings.TrimSpace(expectedVersion) == "" {
		return bizerror.New(bizerror.InvalidArgument, "expectedResourceVersion is required")
	}
	if _, err := GetMCPServerInMesh(ctx, mesh, serverID); err != nil {
		return err
	}
	repo, err := repository.NewServers(ctx.ResourceManager())
	if err != nil {
		return err
	}
	return repo.Delete(mesh, serverID, expectedVersion)
}

// proto.Clone collapses an explicit [] into nil. Only omitted bindings
// should generate default aliases, so keep empty input for validation.
func preserveEmptyBindings(clone, input *meshproto.MCPToolBinding) {
	if input.GetParameters() != nil && clone.Parameters == nil {
		clone.Parameters = []*meshproto.MCPParameterBinding{}
	}
}

func cloneMCPDraftInput(input *meshproto.MCPServerSnapshot) *meshproto.MCPServerSnapshot {
	draft := proto.Clone(input).(*meshproto.MCPServerSnapshot)
	for i, tool := range input.Tools {
		preserveEmptyBindings(draft.Tools[i], tool)
	}
	return draft
}

func CreateMCPServer(ctx consolectx.Context, req *model.MCPServerCreateReq) (*meshresource.MCPServerResource, error) {
	if req == nil || strings.TrimSpace(req.Mesh) == "" || strings.TrimSpace(req.Name) == "" {
		return nil, bizerror.New(bizerror.InvalidArgument, "mesh and name are required")
	}
	if err := business.ValidateServerName(req.Name); err != nil {
		return nil, bizerror.New(bizerror.InvalidArgument, err.Error())
	}
	draft := req.Draft
	if draft == nil {
		draft = &meshproto.MCPServerSnapshot{}
	}
	draft = cloneMCPDraftInput(draft)
	for _, tool := range draft.Tools {
		if tool != nil && strings.TrimSpace(tool.ToolId) == "" {
			tool.ToolId = business.NewToolID()
		}
	}
	if _, err := prepareMCPDraft(ctx, req.Mesh, draft); err != nil {
		return nil, err
	}
	repo, err := repository.NewServers(ctx.ResourceManager())
	if err != nil {
		return nil, err
	}
	return repo.Create(req.Mesh, req.Name, draft)
}

func ReplaceMCPDraft(ctx consolectx.Context, mesh, serverID string, req *model.MCPDraftReq) (*meshresource.MCPServerResource, error) {
	if req == nil || req.Draft == nil || strings.TrimSpace(req.ExpectedResourceVersion) == "" {
		return nil, bizerror.New(bizerror.InvalidArgument, "draft and expectedResourceVersion are required")
	}
	server, err := repository.GetServerForUpdate(ctx.ResourceManager(), mesh, serverID, req.ExpectedResourceVersion)
	if err != nil {
		return nil, err
	}
	draft := cloneMCPDraftInput(req.Draft)
	if _, err := prepareMCPDraft(ctx, mesh, draft); err != nil {
		return nil, err
	}
	return saveMCPDraft(ctx, server, req.ExpectedResourceVersion, draft)
}

func ValidateMCPServer(ctx consolectx.Context, mesh, serverID string) (*model.MCPValidationResult, error) {
	server, err := GetMCPServerInMesh(ctx, mesh, serverID)
	if err != nil {
		return nil, err
	}
	if server.Spec == nil || server.Spec.Draft == nil {
		return invalidMCPValidationResult("InvalidArgument", "server draft is required", ""), nil
	}
	prepared := proto.Clone(server.Spec.Draft).(*meshproto.MCPServerSnapshot)
	result, _, err := validateMCPDraft(ctx, mesh, prepared)
	return result, err
}

func CreateMCPTool(ctx consolectx.Context, mesh, serverID string, req *model.MCPToolReq) (*meshresource.MCPServerResource, *meshproto.MCPToolBinding, error) {
	return saveMCPTool(ctx, mesh, serverID, nil, req)
}

func UpdateMCPTool(ctx consolectx.Context, mesh, serverID, toolID string, req *model.MCPToolReq) (*meshresource.MCPServerResource, *meshproto.MCPToolBinding, error) {
	return saveMCPTool(ctx, mesh, serverID, &toolID, req)
}

func saveMCPTool(ctx consolectx.Context, mesh, serverID string, targetID *string, req *model.MCPToolReq) (*meshresource.MCPServerResource, *meshproto.MCPToolBinding, error) {
	if req == nil || req.Tool == nil || strings.TrimSpace(req.ExpectedResourceVersion) == "" {
		return nil, nil, bizerror.New(bizerror.InvalidArgument, "tool and expectedResourceVersion are required")
	}
	server, err := repository.GetServerForUpdate(ctx.ResourceManager(), mesh, serverID, req.ExpectedResourceVersion)
	if err != nil {
		return nil, nil, err
	}
	if server.Spec == nil || server.Spec.Draft == nil {
		return nil, nil, bizerror.New(bizerror.InvalidArgument, "server draft is required")
	}
	draft := proto.Clone(server.Spec.Draft).(*meshproto.MCPServerSnapshot)
	tool := business.CloneTool(req.Tool)
	preserveEmptyBindings(tool, req.Tool)
	if targetID == nil {
		tool.ToolId = business.NewToolID()
		draft.Tools = append(draft.Tools, tool)
	} else {
		pos := business.FindToolIndex(draft, *targetID)
		if pos < 0 {
			return nil, nil, bizerror.New(bizerror.NotFoundError, fmt.Sprintf("MCP tool %q not found", *targetID))
		}
		tool.ToolId = *targetID
		draft.Tools[pos] = tool
	}
	if _, err := resolveMCPTools(ctx, mesh, tool); err != nil {
		return nil, nil, err
	}
	if err := business.ValidateToolIdentity(draft); err != nil {
		return nil, nil, bizerror.New(bizerror.InvalidArgument, err.Error())
	}
	updated, err := saveMCPDraft(ctx, server, req.ExpectedResourceVersion, draft)
	if err != nil {
		return nil, nil, err
	}
	return updated, tool, nil
}

func DeleteMCPTool(ctx consolectx.Context, mesh, serverID, toolID, expectedVersion string) (*meshresource.MCPServerResource, error) {
	if strings.TrimSpace(expectedVersion) == "" {
		return nil, bizerror.New(bizerror.InvalidArgument, "expectedResourceVersion is required")
	}
	server, err := repository.GetServerForUpdate(ctx.ResourceManager(), mesh, serverID, expectedVersion)
	if err != nil {
		return nil, err
	}
	if server.Spec == nil || server.Spec.Draft == nil {
		return nil, bizerror.New(bizerror.InvalidArgument, "server draft is required")
	}
	toolIndex := business.FindToolIndex(server.Spec.Draft, toolID)
	if toolIndex < 0 {
		return nil, bizerror.New(bizerror.NotFoundError, fmt.Sprintf("MCP tool %q not found", toolID))
	}
	draft := proto.Clone(server.Spec.Draft).(*meshproto.MCPServerSnapshot)
	draft.Tools = append(draft.Tools[:toolIndex], draft.Tools[toolIndex+1:]...)
	return saveMCPDraft(ctx, server, expectedVersion, draft)
}

func saveMCPDraft(ctx consolectx.Context, server *meshresource.MCPServerResource, expectedVersion string, draft *meshproto.MCPServerSnapshot) (*meshresource.MCPServerResource, error) {
	repo, err := repository.NewServers(ctx.ResourceManager())
	if err != nil {
		return nil, err
	}
	return repo.SaveDraft(server, expectedVersion, draft)
}

func PublishMCPServer(ctx consolectx.Context, mesh, serverID string, req *model.MCPPublishReq) (*model.MCPPublishResult, error) {
	if req == nil || strings.TrimSpace(req.ExpectedResourceVersion) == "" {
		return nil, bizerror.New(bizerror.InvalidArgument, "expectedResourceVersion is required")
	}
	if err := requireMCPMesh(mesh); err != nil {
		return nil, err
	}
	repo, err := repository.NewServers(ctx.ResourceManager())
	if err != nil {
		return nil, err
	}
	var validation *model.MCPValidationResult
	var evidence availability.Snapshot
	server, err := repo.Publish(mesh, serverID, req.ExpectedResourceVersion, func(snapshot *meshproto.MCPServerSnapshot) error {
		var err error
		validation, evidence, err = validateMCPDraft(ctx, mesh, snapshot)
		if err != nil {
			return err
		}
		if !validation.Valid {
			return bizerror.New(bizerror.InvalidArgument, validation.Errors[0].Message)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Only a successful publish can introduce new bindings to the live index.
	// Do not overwrite newer discovery evidence during a concurrent refresh.
	if live, ok := ctx.(availability.IndexSource); ok && live.MCPAvailability() != nil && live.DiscoverySyncState(mesh) == evidence.Sync {
		live.MCPAvailability().ToolStates(mesh, server.Spec.Published.Snapshot.Tools, evidence)
	}
	return &model.MCPPublishResult{MCPServerResource: server, Warnings: validation.Warnings}, nil
}

func validateMCPDraft(ctx consolectx.Context, mesh string, draft *meshproto.MCPServerSnapshot) (*model.MCPValidationResult, availability.Snapshot, error) {
	if strings.TrimSpace(draft.Description) == "" {
		return invalidMCPValidationResult("InvalidArgument", "server draft description is required", ""), availability.Snapshot{}, nil
	}
	return validateMCPTools(ctx, mesh, draft.Tools)
}

func validateMCPTools(ctx consolectx.Context, mesh string, tools []*meshproto.MCPToolBinding) (*model.MCPValidationResult, availability.Snapshot, error) {
	source, _ := ctx.(availability.SyncStateSource)
	evidence, err := availability.ReadSnapshot(ctx.ResourceManager(), source, mesh, tools...)
	if err != nil {
		return nil, evidence, err
	}
	if evidence.Unstable {
		return nil, evidence, bizerror.New(bizerror.DiscoveryError, "discovery changed during validation, retry the request")
	}
	if toolID, err := bindMCPTools(mesh, tools, evidence.Providers); err != nil {
		result, err := mcpValidationResult(err, toolID)
		return result, evidence, err
	}
	if err := business.ValidateToolIdentity(&meshproto.MCPServerSnapshot{Tools: tools}); err != nil {
		var toolID string
		if len(tools) == 1 {
			toolID = tools[0].ToolId
		}
		return invalidMCPValidationResult("InvalidArgument", err.Error(), toolID), evidence, nil
	}
	validationErrors := make([]model.MCPValidationIssue, 0)
	warnings := make([]model.MCPValidationIssue, 0)
	syncState := evidence.Sync
	for _, tool := range tools {
		if tool == nil || tool.Operation == nil {
			continue
		}
		identity := availability.Identity{
			Mesh: mesh, ServiceName: tool.Operation.ServiceName,
			Group: tool.Operation.Group, Version: tool.Operation.Version,
		}
		result := availability.Evaluate(evidence, identity, tool.Operation.Protocol)
		if availability.ConfirmedProtocolIncompatibility(result) {
			validationErrors = append(validationErrors, model.MCPValidationIssue{
				Code: "ProtocolIncompatible",
				Message: fmt.Sprintf("service %s has available providers, but none support protocol %q",
					tool.Operation.ServiceName, tool.Operation.Protocol),
				ToolID: tool.ToolId,
			})
			continue
		}
		if !syncState.InitialSyncComplete || !syncState.Healthy {
			warnings = append(warnings, model.MCPValidationIssue{
				Code: "DiscoveryIncomplete",
				Message: fmt.Sprintf("service %s discovery is not synchronized; protocol compatibility cannot be confirmed",
					tool.Operation.ServiceName),
				ToolID: tool.ToolId,
			})
			continue
		}
		if result.Evidence.Complete && !result.Evidence.Available {
			warnings = append(warnings, model.MCPValidationIssue{
				Code: "NoAvailableProvider",
				Message: fmt.Sprintf("service %s has no available provider; protocol compatibility cannot be confirmed",
					tool.Operation.ServiceName),
				ToolID: tool.ToolId,
			})
			continue
		}
		if !result.Evidence.Complete {
			warnings = append(warnings, model.MCPValidationIssue{
				Code: "ProtocolEvidenceIncomplete",
				Message: fmt.Sprintf("service %s has incomplete protocol evidence; compatibility cannot be confirmed",
					tool.Operation.ServiceName),
				ToolID: tool.ToolId,
			})
		}
	}
	return mcpValidationIssues(validationErrors, warnings), evidence, nil
}

// Resolve a private copy against one metadata snapshot per operation. Return
// the failing tool ID so whole-server validation can locate the same error.
func resolveMCPTools(ctx consolectx.Context, mesh string, tools ...*meshproto.MCPToolBinding) (string, error) {
	metadata, err := repository.ListToolProviders(ctx.ResourceManager(), mesh, tools)
	if err != nil {
		return "", err
	}
	return bindMCPTools(mesh, tools, metadata)
}

func bindMCPTools(mesh string, tools []*meshproto.MCPToolBinding, metadata []*meshresource.ServiceProviderMetadataResource) (string, error) {
	for _, tool := range tools {
		if tool == nil || tool.Operation == nil {
			return tool.GetToolId(), bizerror.New(bizerror.InvalidArgument, "tool operation is required")
		}
		if strings.TrimSpace(tool.ToolId) == "" {
			return "", bizerror.New(bizerror.InvalidArgument, "toolId is required for existing draft tools")
		}
		contract, err := business.ResolveOperation(mesh, tool.Operation, tool.Parameters, metadata)
		if err != nil {
			return tool.ToolId, bizerror.New(bizerror.InvalidArgument, err.Error())
		}
		tool.Parameters = contract.Parameters
		tool.InputSchema = contract.InputSchema
		tool.InputFingerprint = contract.InputFingerprint
		tool.OutputFingerprint = contract.OutputFingerprint
		tool.RelatedTypes = contract.RelatedTypes
		tool.ReturnType = contract.ReturnType
	}
	return "", nil
}

func prepareMCPDraft(ctx consolectx.Context, mesh string, draft *meshproto.MCPServerSnapshot) (string, error) {
	if strings.TrimSpace(draft.Description) == "" {
		return "", bizerror.New(bizerror.InvalidArgument, "server draft description is required")
	}
	if toolID, err := resolveMCPTools(ctx, mesh, draft.Tools...); err != nil {
		return toolID, err
	}
	if err := business.ValidateToolIdentity(draft); err != nil {
		return "", bizerror.New(bizerror.InvalidArgument, err.Error())
	}
	return "", nil
}

func GetMCPTool(ctx consolectx.Context, mesh, serverID, toolID string) (*meshproto.MCPToolBinding, error) {
	server, err := GetMCPServerInMesh(ctx, mesh, serverID)
	if err != nil {
		return nil, err
	}
	if server.Spec == nil || server.Spec.Draft == nil {
		return nil, bizerror.New(bizerror.NotFoundError, fmt.Sprintf("MCP tool %q not found", toolID))
	}
	toolIndex := business.FindToolIndex(server.Spec.Draft, toolID)
	if toolIndex < 0 {
		return nil, bizerror.New(bizerror.NotFoundError, fmt.Sprintf("MCP tool %q not found", toolID))
	}
	return business.CloneTool(server.Spec.Draft.Tools[toolIndex]), nil
}

func ValidateMCPTool(ctx consolectx.Context, mesh, serverID, toolID string) (*model.MCPValidationResult, error) {
	tool, err := GetMCPTool(ctx, mesh, serverID, toolID)
	if err != nil {
		return nil, err
	}
	result, _, err := validateMCPTools(ctx, mesh, []*meshproto.MCPToolBinding{tool})
	return result, err
}

func mcpValidationResult(err error, toolID string) (*model.MCPValidationResult, error) {
	result := &model.MCPValidationResult{
		Valid:    err == nil,
		Errors:   make([]model.MCPValidationIssue, 0),
		Warnings: make([]model.MCPValidationIssue, 0),
	}
	if err == nil {
		return result, nil
	}
	var validationError bizerror.Error
	if !errors.As(err, &validationError) || validationError.Code() != bizerror.InvalidArgument {
		return nil, err
	}
	result.Errors = append(result.Errors, model.MCPValidationIssue{
		Code:    string(validationError.Code()),
		Message: validationError.Message(),
		ToolID:  toolID,
	})
	return result, nil
}

func mcpValidationIssues(errors, warnings []model.MCPValidationIssue) *model.MCPValidationResult {
	if errors == nil {
		errors = make([]model.MCPValidationIssue, 0)
	}
	if warnings == nil {
		warnings = make([]model.MCPValidationIssue, 0)
	}
	return &model.MCPValidationResult{
		Valid:    len(errors) == 0,
		Errors:   errors,
		Warnings: warnings,
	}
}

func invalidMCPValidationResult(code, message, toolID string) *model.MCPValidationResult {
	return &model.MCPValidationResult{
		Valid: false,
		Errors: []model.MCPValidationIssue{{
			Code:    code,
			Message: message,
			ToolID:  toolID,
		}},
		Warnings: make([]model.MCPValidationIssue, 0),
	}
}

func requireMCPMesh(mesh string) error {
	if strings.TrimSpace(mesh) == "" {
		return bizerror.New(bizerror.InvalidArgument, "mesh is required")
	}
	return nil
}

type MCPCredentialToken struct {
	Credential model.MCPCredentialView `json:"credential"`
	Token      string                  `json:"token"`
}

func credentialView(credential *meshresource.MCPCredentialResource) model.MCPCredentialView {
	return model.MCPCredentialView{
		ID:              credential.Name,
		Mesh:            credential.Mesh,
		ServerID:        credential.Spec.ServerId,
		ResourceVersion: credential.ResourceVersion,
		DisplayName:     credential.Spec.DisplayName,
		Status:          credential.Spec.Status,
		ExpiresAt:       credential.Spec.ExpiresAt,
		CreatedAt:       credential.Spec.CreatedAt,
	}
}

func ListMCPCredentials(ctx consolectx.Context, mesh, serverID string) ([]model.MCPCredentialView, error) {
	if _, err := GetMCPServerInMesh(ctx, mesh, serverID); err != nil {
		return nil, err
	}
	repo, err := repository.NewCredentials(ctx.ResourceManager())
	if err != nil {
		return nil, err
	}
	credentials, err := repo.List(mesh, serverID)
	if err != nil {
		return nil, err
	}
	views := make([]model.MCPCredentialView, 0, len(credentials))
	for _, credential := range credentials {
		if credential != nil && credential.Spec != nil {
			views = append(views, credentialView(credential))
		}
	}
	return views, nil
}

func CreateMCPCredential(ctx consolectx.Context, mesh, serverID string, req *model.MCPCredentialCreateReq) (*MCPCredentialToken, error) {
	if req == nil || strings.TrimSpace(req.DisplayName) == "" {
		return nil, bizerror.New(bizerror.InvalidArgument, "displayName is required")
	}
	if err := requireMCPMesh(mesh); err != nil {
		return nil, err
	}
	var expiresAt time.Time
	if strings.TrimSpace(req.ExpiresAt) != "" {
		parsed, err := time.Parse(time.RFC3339, req.ExpiresAt)
		if err != nil || !parsed.After(time.Now().UTC()) {
			return nil, bizerror.New(bizerror.InvalidArgument, "expiresAt must be a future RFC3339 timestamp when provided")
		}
		expiresAt = parsed
	}
	repo, err := repository.NewCredentials(ctx.ResourceManager())
	if err != nil {
		return nil, err
	}
	credential, token, err := repo.Create(mesh, serverID, req.DisplayName, expiresAt)
	if err != nil {
		return nil, err
	}
	return &MCPCredentialToken{Credential: credentialView(credential), Token: token}, nil
}

func RevokeMCPCredential(ctx consolectx.Context, mesh, serverID, credentialID, expectedVersion string) (*model.MCPCredentialView, error) {
	if strings.TrimSpace(expectedVersion) == "" {
		return nil, bizerror.New(bizerror.InvalidArgument, "expectedResourceVersion is required")
	}
	repo, err := repository.NewCredentials(ctx.ResourceManager())
	if err != nil {
		return nil, err
	}
	updated, err := repo.Revoke(mesh, serverID, credentialID, expectedVersion)
	if err != nil {
		return nil, err
	}
	view := credentialView(updated)
	return &view, nil
}
