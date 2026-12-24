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
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
	"k8s.io/client-go/tools/cache"

	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	"github.com/apache/dubbo-admin/pkg/core/logger"
	"github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/runtime"
	"github.com/apache/dubbo-admin/pkg/core/store"
	"github.com/apache/dubbo-admin/pkg/core/store/index"
)

// GormStore is a GORM-backed store implementation for Dubbo resources
// It uses GORM for database operations and persists all indices to the resource_indices table
// This implementation is database-agnostic and works with any GORM-supported database
type GormStore struct {
	pool     *ConnectionPool // Shared connection pool with reference counting
	kind     model.ResourceKind
	address  string
	indexers cache.Indexers // Index functions for creating indices
	mu       sync.RWMutex   // Protects indexers
	stopCh   chan struct{}
}

var _ store.ManagedResourceStore = &GormStore{}

// NewGormStore creates a new GORM store for the specified resource kind
func NewGormStore(kind model.ResourceKind, address string, pool *ConnectionPool) *GormStore {
	return &GormStore{
		kind:     kind,
		address:  address,
		pool:     pool,
		indexers: make(cache.Indexers),
		stopCh:   make(chan struct{}),
	}
}

// Init initializes the GORM store by migrating the schema and registering indexers
func (gs *GormStore) Init(_ runtime.BuilderContext) error {
	if err := retryInitOperation(gs.migrate); err != nil {
		return err
	}

	// Register indexers for the resource kind
	indexers := index.IndexersRegistry().Indexers(gs.kind)
	if err := gs.AddIndexers(indexers); err != nil {
		return err
	}

	// Backfill resource_indices from existing ResourceModel rows so that
	// ListByIndexes/HasPrefix work correctly after restarts or upgrades. An
	// older release that rebuilds a whole kind does not use this lock protocol,
	// so mixed-version writable upgrades must follow docs/gorm-store-ha-upgrade.md.
	if err := gs.backfillIndices(); err != nil {
		return fmt.Errorf("failed to backfill indices for %s: %w", gs.kind.ToString(), err)
	}

	logger.Infof("GORM store initialized for resource kind: %s", gs.kind.ToString())
	return nil
}

func (gs *GormStore) migrate() error {
	db := gs.pool.GetDB()
	if err := db.Scopes(TableScope(gs.kind.ToString())).AutoMigrate(&ResourceModel{}); err != nil {
		return fmt.Errorf("failed to migrate schema for %s: %w", gs.kind.ToString(), err)
	}
	if err := db.AutoMigrate(&ResourceIndexModel{}); err != nil {
		return fmt.Errorf("failed to migrate resource_indices: %w", err)
	}
	return nil
}

// Only retry idempotent startup operations. Re-running AutoMigrate after a
// concurrent CREATE rechecks the schema, including any remaining indexes.
func retryInitOperation(run func() error) error {
	for attempt := 0; ; attempt++ {
		err := run()
		if err == nil || attempt >= 3 || !isInitConflict(err) {
			return err
		}
		time.Sleep((10 * time.Millisecond) << attempt)
	}
}

func isInitConflict(err error) bool {
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		switch mysqlErr.Number {
		case 1050, 1060, 1061, 1205, 1213: // Duplicate table/column/index, lock timeout, deadlock.
			return true
		}
		return false
	}
	var pgErr interface{ SQLState() string }
	if errors.As(err, &pgErr) {
		switch pgErr.SQLState() {
		case "42P07", "42701", "42710", "23505", "40P01", "40001":
			// Concurrent CREATE can race on the catalog entry for a serial sequence.
			return true
		}
		return false
	}
	// SQLite exposes its error type only in CGO builds.
	return strings.HasSuffix(err.Error(), "already exists") || strings.HasSuffix(err.Error(), "database is locked")
}

// Start starts the GORM store and monitors for shutdown signal
func (gs *GormStore) Start(_ runtime.Runtime, stopCh <-chan struct{}) error {
	logger.Infof("GORM store started for resource kind: %s", gs.kind.ToString())

	// Monitor stop channel for graceful shutdown in a goroutine
	go func() {
		<-stopCh
		logger.Infof("GORM store for %s received stop signal, initiating graceful shutdown", gs.kind.ToString())

		// Close the internal stop channel to signal any ongoing operations
		close(gs.stopCh)

		// Decrement the reference count and potentially close the connection pool
		if gs.pool != nil {
			if err := gs.pool.Close(); err != nil {
				logger.Errorf("Failed to close connection pool for %s: %v", gs.kind.ToString(), err)
			} else {
				logger.Infof("GORM store for %s shutdown completed", gs.kind.ToString())
			}
		}
	}()

	return nil
}

// Add inserts a new resource into the database
func (gs *GormStore) Add(obj interface{}) error {
	resource, ok := obj.(model.Resource)
	if !ok {
		return bizerror.NewAssertionError("Resource", reflect.TypeOf(obj).Name())
	}

	if resource.ResourceKind() != gs.kind {
		return fmt.Errorf("resource kind mismatch: expected %s, got %s", gs.kind, resource.ResourceKind())
	}

	var count int64
	db := gs.pool.GetDB()
	err := db.Scopes(TableScope(gs.kind.ToString())).Model(&ResourceModel{}).
		Where("resource_key = ?", resource.ResourceKey()).
		Count(&count).Error
	if err != nil {
		return err
	}
	if count > 0 {
		return store.ErrorResourceAlreadyExists(
			resource.ResourceKind().ToString(),
			resource.ResourceMeta().Name,
			resource.ResourceMesh(),
		)
	}

	m, err := gs.storageModel(resource)
	if err != nil {
		return err
	}

	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Scopes(TableScope(gs.kind.ToString())).Create(m).Error; err != nil {
			return err
		}
		if err := gs.insertResourceIndices(tx, resource); err != nil {
			return fmt.Errorf("failed to persist index entries for %s: %w", resource.ResourceKey(), err)
		}
		return nil
	})
}

// Update modifies an existing resource in the database
func (gs *GormStore) Update(obj interface{}) error {
	resource, ok := obj.(model.Resource)
	if !ok {
		return bizerror.NewAssertionError("Resource", reflect.TypeOf(obj).Name())
	}

	if resource.ResourceKind() != gs.kind {
		return fmt.Errorf("resource kind mismatch: expected %s, got %s", gs.kind, resource.ResourceKind())
	}

	m, err := gs.storageModel(resource)
	if err != nil {
		return err
	}

	db := gs.pool.GetDB()
	return db.Transaction(func(tx *gorm.DB) error {
		result := tx.Scopes(TableScope(gs.kind.ToString())).Model(&ResourceModel{}).
			Where("resource_key = ?", resource.ResourceKey()).
			Updates(map[string]interface{}{
				"name": m.Name,
				"mesh": m.Mesh,
				"data": m.Data,
			})

		if result.Error != nil {
			return result.Error
		}

		if result.RowsAffected == 0 {
			return store.ErrorResourceNotFound(
				resource.ResourceKind().ToString(),
				resource.ResourceMeta().Name,
				resource.ResourceMesh(),
			)
		}

		if err := gs.reconcileIndices(tx, resource, gs.GetIndexers()); err != nil {
			return fmt.Errorf("failed to persist index entries for %s: %w", resource.ResourceKey(), err)
		}
		return nil
	})
}

// Delete removes a resource from the database
func (gs *GormStore) Delete(obj interface{}) error {
	resource, ok := obj.(model.Resource)
	if !ok {
		return bizerror.NewAssertionError("Resource", reflect.TypeOf(obj).Name())
	}

	db := gs.pool.GetDB()
	return db.Transaction(func(tx *gorm.DB) error {
		result := tx.Scopes(TableScope(gs.kind.ToString())).
			Where("resource_key = ?", resource.ResourceKey()).
			Delete(&ResourceModel{})

		if result.Error != nil {
			return result.Error
		}

		if result.RowsAffected == 0 {
			return store.ErrorResourceNotFound(
				resource.ResourceKind().ToString(),
				resource.ResourceMeta().Name,
				resource.ResourceMesh(),
			)
		}

		return tx.Where("resource_kind = ? AND resource_key = ?", gs.kind.ToString(), resource.ResourceKey()).
			Delete(&ResourceIndexModel{}).Error
	})
}

// List returns all resources of the configured kind from the database
func (gs *GormStore) List() []interface{} {
	var models []ResourceModel
	db := gs.pool.GetDB()
	if err := db.Scopes(TableScope(gs.kind.ToString())).Model(&ResourceModel{}).Find(&models).Error; err != nil {
		logger.Errorf("failed to list resources: %v", err)
		return []interface{}{}
	}

	result := make([]interface{}, 0, len(models))
	for _, m := range models {
		resource, err := m.ToResource()
		if err != nil {
			logger.Errorf("failed to deserialize resource: %v", err)
			continue
		}
		result = append(result, resource)
	}
	return result
}

// ListKeys returns all resource keys of the configured kind from the database
func (gs *GormStore) ListKeys() []string {
	var keys []string
	db := gs.pool.GetDB()
	if err := db.Scopes(TableScope(gs.kind.ToString())).Model(&ResourceModel{}).Pluck("resource_key", &keys).Error; err != nil {
		logger.Errorf("failed to list keys: %v", err)
		return []string{}
	}
	return keys
}

// Get retrieves a resource by its object reference
func (gs *GormStore) Get(obj interface{}) (item interface{}, exists bool, err error) {
	resource, ok := obj.(model.Resource)
	if !ok {
		return nil, false, bizerror.NewAssertionError("Resource", reflect.TypeOf(obj).Name())
	}
	return gs.GetByKey(resource.ResourceKey())
}

// GetByKey retrieves a resource by its unique key
func (gs *GormStore) GetByKey(key string) (item interface{}, exists bool, err error) {
	var m ResourceModel
	db := gs.pool.GetDB()
	result := db.Scopes(TableScope(gs.kind.ToString())).
		Where("resource_key = ?", key).
		First(&m)

	if result.Error != nil {
		if errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, result.Error
	}

	resource, err := m.ToResource()
	if err != nil {
		return nil, false, err
	}

	return resource, true, nil
}

// Replace atomically replaces all resources in the database with the provided list
func (gs *GormStore) Replace(list []interface{}, _ string) error {
	db := gs.pool.GetDB()
	return db.Transaction(func(tx *gorm.DB) error {
		// Delete all existing records for this resource kind
		if err := tx.Scopes(TableScope(gs.kind.ToString())).
			Delete(&ResourceModel{}, "1=1").Error; err != nil {
			return err
		}

		// Delete all index entries for this resource kind
		if err := tx.Where("resource_kind = ?", gs.kind.ToString()).
			Delete(&ResourceIndexModel{}).Error; err != nil {
			return err
		}

		// Return early if list is empty
		if len(list) == 0 {
			return nil
		}

		// Convert all resources to ResourceModel
		models := make([]*ResourceModel, 0, len(list))
		resources := make([]model.Resource, 0, len(list))
		for _, obj := range list {
			resource, ok := obj.(model.Resource)
			if !ok {
				return bizerror.NewAssertionError("Resource", reflect.TypeOf(obj).Name())
			}

			m, err := gs.storageModel(resource)
			if err != nil {
				return err
			}
			models = append(models, m)
			resources = append(resources, resource)
		}

		// Batch insert all models at once
		if err := tx.Scopes(TableScope(gs.kind.ToString())).CreateInBatches(models, 100).Error; err != nil {
			return err
		}

		// Persist all index entries in bulk
		var indexEntries []ResourceIndexModel
		indexers := gs.GetIndexers()
		for _, resource := range resources {
			entries, err := gs.buildIndices(resource, indexers)
			if err != nil {
				return err
			}
			indexEntries = append(indexEntries, entries...)
		}

		if len(indexEntries) > 0 {
			if err := tx.CreateInBatches(&indexEntries, 100).Error; err != nil {
				return fmt.Errorf("failed to persist index entries during replace: %w", err)
			}
		}

		return nil
	})
}

func (gs *GormStore) Resync() error {
	return nil
}

func (gs *GormStore) Index(indexName string, obj interface{}) ([]interface{}, error) {
	if !gs.IndexExists(indexName) {
		return nil, fmt.Errorf("index %s does not exist", indexName)
	}

	indexers := gs.GetIndexers()
	indexFunc := indexers[indexName]
	indexValues, err := indexFunc(obj)
	if err != nil {
		return nil, err
	}

	if len(indexValues) == 0 {
		return []interface{}{}, nil
	}

	return gs.findByIndex(indexName, indexValues[0])
}

// ListMeshKeys returns the keys of the resources in mesh from their rows, not
// the index table, which a replica's index rebuild can briefly leave
// incomplete. Keys are read without decoding the resources, and mesh is
// compared byte for byte whatever the column collation.
func (gs *GormStore) ListMeshKeys(mesh string) ([]string, error) {
	var rows []ResourceModel
	err := gs.pool.GetDB().Scopes(TableScope(gs.kind.ToString())).
		Select("resource_key", "mesh").Where("mesh = ?", mesh).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.Mesh == mesh {
			keys = append(keys, row.ResourceKey)
		}
	}
	return keys, nil
}

func (gs *GormStore) IndexKeys(indexName, indexedValue string) ([]string, error) {
	if !gs.IndexExists(indexName) {
		return nil, fmt.Errorf("index %s does not exist", indexName)
	}

	return gs.indexKeysFromDB(indexName, indexedValue, false)
}

func (gs *GormStore) indexKeysWhere(indexName, predicate, value string) ([]string, error) {
	keys := []string{}
	err := gs.pool.GetDB().Model(&ResourceIndexModel{}).
		Where("resource_kind = ? AND index_name = ?", gs.kind.ToString(), indexName).
		Where(predicate, value).
		Distinct("resource_key").Pluck("resource_key", &keys).Error
	return keys, err
}

func (gs *GormStore) ListIndexFuncValues(indexName string) []string {
	if !gs.IndexExists(indexName) {
		return []string{}
	}

	var values []string
	db := gs.pool.GetDB()
	if err := db.Model(&ResourceIndexModel{}).
		Where("resource_kind = ? AND index_name = ?", gs.kind.ToString(), indexName).
		Distinct("index_value").
		Pluck("index_value", &values).Error; err != nil {
		logger.Errorf("failed to list index func values for %s: %v", indexName, err)
		return []string{}
	}
	var full []string
	short := values[:0]
	for _, v := range values {
		if _, bounded := serviceIndexPrefix(indexName, v); bounded {
			full = append(full, v)
		} else {
			short = append(short, v)
		}
	}
	if len(full) == 0 {
		return values
	}
	expanded, err := gs.expandServiceIndex(indexName, full)
	if err != nil {
		logger.Errorf("failed to expand service index %s: %v", indexName, err)
		return nil
	}
	for _, value := range expanded {
		short = append(short, value)
	}
	slices.Sort(short)
	return slices.Compact(short)
}

func (gs *GormStore) ByIndex(indexName, indexedValue string) ([]interface{}, error) {
	if !gs.IndexExists(indexName) {
		return nil, fmt.Errorf("index %s does not exist", indexName)
	}

	return gs.findByIndex(indexName, indexedValue)
}

func (gs *GormStore) GetIndexers() cache.Indexers {
	gs.mu.RLock()
	defer gs.mu.RUnlock()

	result := make(cache.Indexers, len(gs.indexers))
	for k, v := range gs.indexers {
		result[k] = v
	}
	return result
}

func (gs *GormStore) AddIndexers(newIndexers cache.Indexers) error {
	gs.mu.Lock()
	defer gs.mu.Unlock()

	for name, indexFunc := range newIndexers {
		if _, exists := gs.indexers[name]; exists {
			return fmt.Errorf("indexer %s already exists", name)
		}
		gs.indexers[name] = indexFunc
	}

	return nil
}

func (gs *GormStore) GetByKeys(keys []string) ([]model.Resource, error) {
	if len(keys) == 0 {
		return []model.Resource{}, nil
	}

	var models []ResourceModel
	db := gs.pool.GetDB()
	err := db.Scopes(TableScope(gs.kind.ToString())).Model(&ResourceModel{}).
		Where("resource_key IN ?", keys).
		Find(&models).Error
	if err != nil {
		return nil, err
	}

	resources := make([]model.Resource, 0, len(models))
	for _, m := range models {
		resource, err := m.ToResource()
		if err != nil {
			return nil, err
		}
		resources = append(resources, resource)
	}

	// Match the byte order used to select page keys, regardless of DB collation.
	sort.Slice(resources, func(i, j int) bool {
		return resources[i].ResourceKey() < resources[j].ResourceKey()
	})
	return resources, nil
}

func (gs *GormStore) ListByIndexes(indexes []index.IndexCondition) ([]model.Resource, error) {
	keys, err := gs.getKeysByIndexes(indexes)
	if err != nil {
		return nil, err
	}
	return gs.GetByKeys(keys)
}

func (gs *GormStore) PageListByIndexes(indexes []index.IndexCondition, pq model.PageReq) (*model.PageData[model.Resource], error) {
	keys, err := gs.getKeysByIndexes(indexes)
	if err != nil {
		return nil, err
	}

	sort.Strings(keys)
	total := len(keys)

	if pq.PageOffset >= total {
		return model.NewPageData(total, pq.PageOffset, pq.PageSize, []model.Resource{}), nil
	}

	end := pq.PageOffset + pq.PageSize
	if end > total {
		end = total
	}

	pageKeys := keys[pq.PageOffset:end]
	resources, err := gs.GetByKeys(pageKeys)
	if err != nil {
		return nil, err
	}

	return model.NewPageData(total, pq.PageOffset, pq.PageSize, resources), nil
}

func (gs *GormStore) findByIndex(indexName, indexedValue string) ([]interface{}, error) {
	keys, err := gs.IndexKeys(indexName, indexedValue)
	if err != nil {
		return nil, err
	}

	// Fetch resources from DB by keys
	resources, err := gs.GetByKeys(keys)
	if err != nil {
		return nil, err
	}

	// Convert to []interface{}
	result := make([]interface{}, len(resources))
	for i, resource := range resources {
		result[i] = resource
	}

	return result, nil
}

func (gs *GormStore) getKeysByIndexes(indexes []index.IndexCondition) ([]string, error) {
	if len(indexes) == 0 {
		return []string{}, nil
	}

	var keySet map[string]struct{}
	first := true

	for _, condition := range indexes {
		var keys []string
		var err error
		switch condition.Operator {
		case index.Equals:
			keys, err = gs.IndexKeys(condition.IndexName, condition.Value)
		case index.HasPrefix:
			keys, err = gs.indexKeysFromDB(condition.IndexName, condition.Value, true)
		default:
			return nil, bizerror.New(bizerror.InvalidArgument, "operator not yet supported: "+string(condition.Operator))
		}
		if err != nil {
			return nil, err
		}

		if first {
			keySet = make(map[string]struct{}, len(keys))
			for _, key := range keys {
				keySet[key] = struct{}{}
			}
			first = false
		} else {
			nextSet := make(map[string]struct{}, len(keys))
			for _, key := range keys {
				if _, exists := keySet[key]; exists {
					nextSet[key] = struct{}{}
				}
			}
			keySet = nextSet
		}
	}

	result := make([]string, 0, len(keySet))
	for key := range keySet {
		result = append(result, key)
	}

	return result, nil
}

// Use a single explicit escape character across MySQL, PostgreSQL and SQLite.
var prefixEscaper = strings.NewReplacer("!", "!!", "%", "!%", "_", "!_", "\\", "!\\")

// Store a searchable prefix for long service indexes. A full-width match
// is only a candidate: different versions or groups may share that prefix.
func serviceIndexPrefix(name, value string) (key string, fullWidth bool) {
	switch name {
	case index.ByServiceName, index.ByServiceProviderServiceName, index.ByServiceConsumerServiceName,
		index.ByServiceProviderServiceKey, index.ByServiceConsumerServiceKey,
		index.ByServiceProviderAppName, index.ByServiceConsumerAppName,
		index.ByRPCInstanceAppName, index.ByInstanceAppNameIndex, index.ByInstanceNameIndex:
		size := utf8.RuneCountInString(value)
		if size > 255 {
			return string([]rune(value)[:255]), true
		}
		return value, size == 255
	}
	return value, false
}

func (gs *GormStore) indexKeysFromDB(name, value string, prefix bool) ([]string, error) {
	var keys []string
	if key, fullWidth := serviceIndexPrefix(name, value); fullWidth {
		expanded, err := gs.expandServiceIndex(name, []string{key})
		if err != nil {
			return nil, err
		}
		for k, v := range expanded {
			if v == value || (prefix && strings.HasPrefix(v, value)) {
				keys = append(keys, k)
			}
		}
		return keys, nil
	}
	if prefix {
		return gs.indexKeysWhere(name, "index_value LIKE ? ESCAPE '!'", prefixEscaper.Replace(value)+"%")
	}
	return gs.indexKeysWhere(name, "index_value = ?", value)
}

// Each application name, service name or identity index has one value per resource. Read only
// the rows sharing the requested prefixes, including exact 255-character names.
func (gs *GormStore) expandServiceIndex(name string, prefixes []string) (map[string]string, error) {
	db := gs.pool.GetDB()
	keys := db.Model(&ResourceIndexModel{}).Select("resource_key").
		Where("resource_kind = ? AND index_name = ? AND index_value IN ?", gs.kind.ToString(), name, prefixes)
	var rows []ResourceModel
	if err := db.Scopes(TableScope(gs.kind.ToString())).Where("resource_key IN (?)", keys).Find(&rows).Error; err != nil {
		return nil, err
	}
	indexFunc := gs.GetIndexers()[name]
	if indexFunc == nil {
		return nil, fmt.Errorf("index %s does not exist", name)
	}
	result := make(map[string]string, len(rows))
	for _, row := range rows {
		r, err := indexResource(&row)
		if err != nil {
			return nil, err
		}
		values, err := indexFunc(r)
		if err != nil {
			return nil, err
		}
		if len(values) > 0 {
			result[row.ResourceKey] = values[0]
		}
	}
	return result, nil
}

// IndexExists checks if an indexer with the given name exists
func (gs *GormStore) IndexExists(indexName string) bool {
	gs.mu.RLock()
	defer gs.mu.RUnlock()
	_, exists := gs.indexers[indexName]
	return exists
}

// Pool returns the connection pool for this store
// Used by other components (e.g., leader election) that need direct DB access
// Returns interface{} to satisfy the poolProvider interface in pkg/core/store
func (gs *GormStore) Pool() interface{} {
	return gs.pool
}
