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
	"fmt"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"k8s.io/client-go/tools/cache"

	"github.com/apache/dubbo-admin/pkg/core/logger"
	"github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store/index"
)

const indexBatchSize = 100

func (gs *GormStore) buildIndices(resource model.Resource, indexers cache.Indexers) ([]ResourceIndexModel, error) {
	var entries []ResourceIndexModel
	for name, fn := range indexers {
		values, err := fn(resource)
		if err != nil {
			return nil, fmt.Errorf("compute index %s: %w", name, err)
		}
		seen := make(map[string]bool, len(values))
		for _, value := range values {
			value, _ = serviceIndexPrefix(name, value)
			if seen[value] {
				continue
			}
			seen[value] = true
			entries = append(entries, ResourceIndexModel{
				ResourceKind: gs.kind.ToString(),
				ResourceKey:  resource.ResourceKey(),
				IndexName:    name,
				IndexValue:   value,
				Operator:     string(index.Equals),
			})
		}
	}
	return entries, nil
}

// A new resource must have fresh index IDs. A concurrent orphan cleanup may
// still hold the IDs of a previous resource that used this key.
func (gs *GormStore) insertResourceIndices(tx *gorm.DB, resource model.Resource) error {
	entries, err := gs.buildIndices(resource, gs.GetIndexers())
	if err != nil {
		return err
	}
	var stale []uint
	if err := tx.Model(&ResourceIndexModel{}).
		Where("resource_kind = ? AND resource_key = ?", gs.kind.ToString(), resource.ResourceKey()).
		Pluck("id", &stale).Error; err != nil {
		return err
	}
	return gs.applyIndexDiff(tx, resource.ResourceKey(), entries, stale)
}

// Compare the logical columns only. Consume each expected entry once so
// historical duplicates are removed without rewriting the surviving row.
func indexDiff(expected, existing []ResourceIndexModel, indexers cache.Indexers) ([]ResourceIndexModel, []uint) {
	missing := make(map[ResourceIndexModel]bool, len(expected))
	for _, entry := range expected {
		missing[entry] = true
	}
	var stale []uint
	for _, entry := range existing {
		if _, owned := indexers[entry.IndexName]; !owned {
			continue // May belong to a newer replica during a rolling upgrade.
		}
		id := entry.ID
		entry.ID = 0
		if missing[entry] {
			delete(missing, entry)
		} else {
			stale = append(stale, id)
		}
	}
	var inserts []ResourceIndexModel
	for entry := range missing {
		inserts = append(inserts, entry)
	}
	return inserts, stale
}

func (gs *GormStore) applyIndexDiff(tx *gorm.DB, key string, inserts []ResourceIndexModel, stale []uint) error {
	if len(inserts) > 0 {
		if err := tx.CreateInBatches(&inserts, indexBatchSize).Error; err != nil {
			return err
		}
	}
	for len(stale) > 0 {
		n := min(len(stale), indexBatchSize)
		if err := tx.Where("resource_kind = ? AND resource_key = ? AND id IN ?", gs.kind.ToString(), key, stale[:n]).
			Delete(&ResourceIndexModel{}).Error; err != nil {
			return err
		}
		stale = stale[n:]
	}
	return nil
}

// The caller must already hold the resource row lock, either from UPDATE
// or SELECT FOR UPDATE. All writers acquire the resource before its indices.
func (gs *GormStore) reconcileIndices(tx *gorm.DB, resource model.Resource, indexers cache.Indexers) error {
	expected, err := gs.buildIndices(resource, indexers)
	if err != nil {
		return err
	}
	var existing []ResourceIndexModel
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("resource_kind = ? AND resource_key = ?", gs.kind.ToString(), resource.ResourceKey()).
		Find(&existing).Error; err != nil {
		return err
	}
	inserts, stale := indexDiff(expected, existing, indexers)
	return gs.applyIndexDiff(tx, resource.ResourceKey(), inserts, stale)
}

// Never reconcile a different key from the one scanned or locked. Legacy
// or corrupt payloads can decode successfully yet identify another resource.
func indexResource(row *ResourceModel) (model.Resource, error) {
	resource, err := row.ToResource()
	if err != nil {
		return nil, err
	}
	if resource.ResourceKey() != row.ResourceKey || resource.ResourceKind().ToString() != row.ResourceKind {
		return nil, fmt.Errorf("resource identity differs from stored key %q", row.ResourceKey)
	}
	return resource, nil
}

// backfillIndices uses unlocked batches only to identify candidates. A
// healthy store needs no write transactions, even when several replicas start.
func (gs *GormStore) backfillIndices() error {
	db := gs.pool.GetDB()
	indexers := gs.GetIndexers()
	var cursor uint
	for len(indexers) > 0 {
		var rows []ResourceModel
		if err := db.Scopes(TableScope(gs.kind.ToString())).Where("id > ?", cursor).
			Order("id").Limit(indexBatchSize).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			break
		}
		keys := make([]string, len(rows))
		for i, row := range rows {
			keys[i] = row.ResourceKey
		}
		var entries []ResourceIndexModel
		if err := db.Where("resource_kind = ? AND resource_key IN ?", gs.kind.ToString(), keys).
			Find(&entries).Error; err != nil {
			return err
		}
		byKey := make(map[string][]ResourceIndexModel)
		for _, entry := range entries {
			byKey[entry.ResourceKey] = append(byKey[entry.ResourceKey], entry)
		}
		for _, row := range rows {
			resource, err := indexResource(&row)
			if err != nil {
				logger.Warnf("backfill: decode %s: %v", row.ResourceKey, err)
				continue
			}
			expected, err := gs.buildIndices(resource, indexers)
			if err != nil {
				logger.Warnf("backfill %s: %v", row.ResourceKey, err)
				continue
			}
			inserts, stale := indexDiff(expected, byKey[row.ResourceKey], indexers)
			if len(inserts)+len(stale) == 0 {
				continue
			}
			if err := gs.recheckIndices(row.ResourceKey, indexers, nil); err != nil {
				return err
			}
		}
		cursor = rows[len(rows)-1].ID
	}
	return gs.cleanOrphanIndices()
}

func (gs *GormStore) cleanOrphanIndices() error {
	db := gs.pool.GetDB()
	resources := db.Table(TableNameForKind(gs.kind.ToString())).Select("1").
		Where("resource_key = resource_indices.resource_key")
	var cursor uint
	for {
		var rows []ResourceIndexModel
		if err := db.Select("id", "resource_key").
			Where("resource_kind = ? AND id > ? AND NOT EXISTS (?)", gs.kind.ToString(), cursor, resources).
			Order("id").Limit(indexBatchSize).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		candidates := make(map[string][]uint)
		for _, row := range rows {
			candidates[row.ResourceKey] = append(candidates[row.ResourceKey], row.ID)
		}
		for key, ids := range candidates {
			if err := gs.recheckIndices(key, nil, ids); err != nil {
				return err
			}
		}
		cursor = rows[len(rows)-1].ID
	}
}

func (gs *GormStore) recheckIndices(key string, indexers cache.Indexers, orphanIDs []uint) error {
	db := gs.pool.GetDB()
	return retryInitOperation(func() error {
		return db.Transaction(func(tx *gorm.DB) error {
			var row ResourceModel
			result := tx.Scopes(TableScope(gs.kind.ToString())).Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("resource_key = ?", key).Limit(1).Find(&row)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				// PostgreSQL cannot lock an absent row. Only delete the old
				// IDs observed by the scan, never rows from a concurrent Add.
				return gs.applyIndexDiff(tx, key, nil, orphanIDs)
			}
			if len(orphanIDs) > 0 {
				return nil
			}
			resource, err := indexResource(&row)
			if err != nil {
				return err
			}
			return gs.reconcileIndices(tx, resource, indexers)
		})
	})
}
