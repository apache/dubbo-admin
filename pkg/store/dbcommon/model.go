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

package dbcommon

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gorm.io/gorm"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/core/resource/model"
)

// ResourceModel is the database model for storing Dubbo resources
// It uses dynamic table naming based on ResourceKind to improve query performance
// Note: TableName() method is intentionally removed as GORM caches it.
// Use TableScope() instead for dynamic table names.
type ResourceModel struct {
	ID           uint      `gorm:"primarykey"`                             // Auto-incrementing primary key
	ResourceKey  string    `gorm:"type:varchar(255);uniqueIndex;not null"` // Unique identifier for the resource
	ResourceKind string    `gorm:"not null"`                               // Type of resource (e.g., "Application", "ServiceProviderMapping")
	Name         string    `gorm:"index;not null"`                         // Resource name, indexed for fast lookups
	Mesh         string    `gorm:"index;not null"`                         // Mesh identifier, indexed for filtering by mesh
	Data         []byte    `gorm:"type:text;not null"`                     // JSON-encoded resource data
	CreatedAt    time.Time `gorm:"autoCreateTime"`                         // Automatically set on creation
	UpdatedAt    time.Time `gorm:"autoUpdateTime"`                         // Automatically updated on modification
}

// TableNameForKind returns the table name for a given ResourceKind
// Uses dynamic table naming: each ResourceKind gets its own table
// e.g., "Application" -> "resources_application", "ServiceProviderMapping" -> "resources_service_provider_mapping"
func TableNameForKind(kind string) string {
	if kind == "" {
		return "resources"
	}
	// Convert ResourceKind to snake_case table name with "resources_" prefix
	return "resources_" + toSnakeCase(kind)
}

// TableScope returns a GORM scope function that sets the table name dynamically
// This is the recommended approach for dynamic table names as TableName() is cached by GORM
// Usage: db.Scopes(TableScope(kind)).Find(&models)
func TableScope(kind string) func(db *gorm.DB) *gorm.DB {
	return func(db *gorm.DB) *gorm.DB {
		return db.Table(TableNameForKind(kind))
	}
}

// toSnakeCase converts a string to snake_case
// e.g., "ServiceProviderMapping" -> "service_provider_mapping", "RPCInstance" -> "rpc_instance"
func toSnakeCase(s string) string {
	var result strings.Builder
	runes := []rune(s)

	for i := 0; i < len(runes); i++ {
		r := runes[i]

		if unicode.IsUpper(r) {
			// Add underscore before uppercase letter if:
			// 1. Not at the beginning
			// 2. Previous char is lowercase or
			// 3. Next char exists and is lowercase (for handling acronyms like "RPCInstance")
			if i > 0 {
				prevIsLower := unicode.IsLower(runes[i-1])
				nextIsLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])

				if prevIsLower || nextIsLower {
					result.WriteRune('_')
				}
			}
			result.WriteRune(unicode.ToLower(r))
		} else {
			result.WriteRune(r)
		}
	}
	return result.String()
}

// Older binaries rebuild their indexes from spec at startup. Only the stored
// copy needs a short identity. Keep full values for lossless reads.
const (
	longServiceIdentity = "dubbo.apache.org/long-service-identity"
	longApplicationName = "dubbo.apache.org/long-application-name"
	longInstanceName    = "dubbo.apache.org/long-instance-name"
)

func indexedFields(r model.Resource) (name, version, group, app *string) {
	switch res := r.(type) {
	case *meshresource.ServiceProviderMetadataResource:
		if spec := res.Spec; spec != nil {
			return &spec.ServiceName, &spec.Version, &spec.Group, &spec.ProviderAppName
		}
	case *meshresource.ServiceConsumerMetadataResource:
		if spec := res.Spec; spec != nil {
			return &spec.ServiceName, &spec.Version, &spec.Group, &spec.ConsumerAppName
		}
	case *meshresource.RPCInstanceResource:
		if spec := res.Spec; spec != nil {
			return &spec.Name, nil, nil, &spec.AppName
		}
	case *meshresource.InstanceResource:
		if spec := res.Spec; spec != nil {
			return &spec.Name, nil, nil, &spec.AppName
		}
	case *meshresource.ServiceResource:
		if spec := res.Spec; spec != nil {
			return &spec.Name, &spec.Version, &spec.Group, nil
		}
	}
	return nil, nil, nil, nil
}

func resourceForStorage(r model.Resource) model.Resource {
	name, version, group, app := indexedFields(r)
	if name == nil {
		return r
	}
	value := *name
	if version != nil && r.ResourceKind() != meshresource.ServiceKind {
		value = meshresource.BuildServiceIdentityKey(*name, *version, *group)
	}
	longName := utf8.RuneCountInString(value) > 255
	longApp := app != nil && utf8.RuneCountInString(*app) > 255
	if !longName && !longApp {
		return r
	}
	r = r.DeepCopyObject().(model.Resource)
	name, version, group, app = indexedFields(r)
	meta := r.(metav1.Object)
	annotations := meta.GetAnnotations()
	if annotations == nil {
		annotations = make(map[string]string)
		meta.SetAnnotations(annotations)
	}
	if longName && version == nil {
		annotations[longInstanceName] = *name
		*name = meshresource.ZKMetadataName("", value)
	} else if longName {
		full, _ := json.Marshal([3]string{*name, *version, *group})
		annotations[longServiceIdentity] = string(full)
		*name, *version, *group = meshresource.ZKMetadataName("", value), "", ""
	}
	if longApp {
		annotations[longApplicationName] = *app
		*app = meshresource.ZKMetadataName("", *app)
	}
	return r
}

// ToResource converts the database model back to a Resource object
// Unmarshals the JSON data and returns the typed resource
func (rm *ResourceModel) ToResource() (model.Resource, error) {
	newFunc, err := model.ResourceSchemaRegistry().NewResourceFunc(model.ResourceKind(rm.ResourceKind))
	if err != nil {
		return nil, err
	}
	resource := newFunc()
	if err := json.Unmarshal(rm.Data, resource); err != nil {
		return nil, err
	}
	annotations := resource.ResourceMeta().Annotations
	name, version, group, app := indexedFields(resource)
	if full, ok := annotations[longApplicationName]; ok && app != nil && *app == meshresource.ZKMetadataName("", full) {
		*app = full
		delete(annotations, longApplicationName)
	}
	if full, ok := annotations[longInstanceName]; ok && name != nil && version == nil && *name == meshresource.ZKMetadataName("", full) {
		*name = full
		delete(annotations, longInstanceName)
	}
	if full, ok := annotations[longServiceIdentity]; ok && version != nil && strings.HasPrefix(*name, "zk:") {
		var fields [3]string
		if err := json.Unmarshal([]byte(full), &fields); err != nil {
			return nil, err
		}
		*name, *version, *group = fields[0], fields[1], fields[2]
		delete(annotations, longServiceIdentity)
	}
	return resource, nil
}

func (gs *GormStore) storageModel(resource model.Resource) (*ResourceModel, error) {
	row, err := FromResource(resource)
	if err != nil {
		return nil, err
	}
	switch gs.pool.GetDB().Dialector.Name() {
	case "postgres":
		if n := utf8.RuneCountInString(row.ResourceKey); n > 255 {
			return nil, fmt.Errorf("PostgreSQL %s key length %d exceeds 255 characters", row.ResourceKind, n)
		}
	case "mysql":
		// Only the indexed search column is bounded. The key and JSON retain their identity.
		if utf8.RuneCountInString(row.Name) > 191 {
			row.Name = string([]rune(row.Name)[:191])
		}
	}
	return row, nil
}

// FromResource converts a Resource object to a database model
// Marshals the resource to JSON and populates the model fields
func FromResource(resource model.Resource) (*ResourceModel, error) {
	data, err := json.Marshal(resourceForStorage(resource))
	if err != nil {
		return nil, err
	}

	return &ResourceModel{
		ResourceKey:  resource.ResourceKey(),
		ResourceKind: resource.ResourceKind().ToString(),
		Name:         resource.ResourceMeta().Name,
		Mesh:         resource.ResourceMesh(),
		Data:         data,
	}, nil
}

// ResourceIndexModel represents a persisted index entry in the database
// This table stores index mappings to enable prefix queries and provide index persistence
// across multiple replicas in distributed deployments
// Table: resource_indices (shared across all resource kinds)
type ResourceIndexModel struct {
	ID           uint   `gorm:"primarykey"`                                           // Auto-incrementing primary key
	ResourceKind string `gorm:"type:varchar(64);not null;index:idx_kind_name_value"`  // Resource kind (e.g., "Instance")
	IndexName    string `gorm:"type:varchar(128);not null;index:idx_kind_name_value"` // Index name (e.g., "idx_instance_ip")
	IndexValue   string `gorm:"type:varchar(255);not null;index:idx_kind_name_value"` // Indexed value (e.g., "192.168.1.1")
	ResourceKey  string `gorm:"type:varchar(255);not null;index:idx_resource_key"`    // Resource unique key
	Operator     string `gorm:"type:varchar(32);not null;default:Equals"`             // Index operator type, e.g., Equals, HasPrefix
}

// TableName specifies the table name for ResourceIndexModel
// Unlike ResourceModel which uses dynamic per-kind tables, resource_indices is a shared global table
func (ResourceIndexModel) TableName() string {
	return "resource_indices"
}
