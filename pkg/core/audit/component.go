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

package audit

import (
	"context"
	"errors"
	"math"
	"time"

	"gorm.io/gorm"

	auditcfg "github.com/apache/dubbo-admin/pkg/config/audit"
	storecfg "github.com/apache/dubbo-admin/pkg/config/store"
	"github.com/apache/dubbo-admin/pkg/core/lock"
	"github.com/apache/dubbo-admin/pkg/core/logger"
	"github.com/apache/dubbo-admin/pkg/core/runtime"
)

const ComponentType runtime.ComponentType = "operation audit"

type Component interface {
	runtime.Component
	AuditService() AuditService
}

type dbBorrower interface {
	AcquireDB() (*gorm.DB, func() error, bool)
}

type component struct {
	service *Service
	release func() error
	done    chan struct{}
}

func init()                                      { runtime.RegisterComponent(&component{}) }
func (c *component) Type() runtime.ComponentType { return ComponentType }
func (c *component) Order() int                  { return math.MaxInt - 4 }
func (c *component) RequiredDependencies() []runtime.ComponentType {
	return []runtime.ComponentType{runtime.ResourceStore}
}

func (c *component) Init(ctx runtime.BuilderContext) error {
	cfg := ctx.Config().Audit
	if cfg == nil {
		cfg = auditcfg.Default()
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	*c = component{done: make(chan struct{})}
	if ctx.Config().Store.Type == storecfg.Memory {
		c.service = NewService(NewMemoryRepository(min(cfg.MemoryCapacity, int(cfg.MaxRecords))), *cfg)
		return nil
	}
	comp, _ := ctx.GetActivatedComponent(runtime.ResourceStore)
	if src, ok := comp.(dbBorrower); ok {
		if db, release, available := src.AcquireDB(); available {
			if err := migrate(ctx.AppContext(), db); err != nil {
				logger.Warnf("operation audit migration failed (%T), queries unavailable", err)
				_ = release()
				return nil
			}
			c.release = release
			c.service = NewService(NewGormRepository(db), *cfg)
			return nil
		}
	}
	logger.Warnf("operation audit database unavailable, queries disabled")
	return nil
}

// Concurrent cold starts can race between GORM's existence checks and DDL.
// Retry the whole migration so a partially created set of indexes is repaired.
func migrate(parent context.Context, db *gorm.DB) error {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	var err error
	for attempt := range 5 {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After((50 * time.Millisecond) << (attempt - 1)):
			}
		}
		err = quietDB(db).WithContext(ctx).AutoMigrate(&auditModel{})
		if err == nil {
			return nil
		}
	}
	return err
}

func (c *component) AuditService() AuditService {
	if c.service == nil {
		return nil
	}
	return c.service
}

func (c *component) WaitForDone() {
	if c.done != nil {
		<-c.done
	}
}

// The runtime signals all components at once. Give active requests a bounded
// chance to submit before closing the queue, independently of the writer budget.
func waitForRequests(rt runtime.Runtime, timeout time.Duration) {
	if rt == nil {
		return
	}
	console, _ := rt.GetComponent(runtime.Console)
	server, ok := console.(interface{ RequestsDrained() <-chan struct{} })
	if !ok {
		return
	}
	select {
	case <-server.RequestsDrained():
	case <-time.After(timeout):
		logger.Warnf("operation audit timed out waiting for console requests after %s", timeout)
	}
}

func (c *component) Start(rt runtime.Runtime, stop <-chan struct{}) error {
	defer close(c.done)
	if c.service == nil {
		return nil
	}
	var locker lock.Lock
	if c.release != nil {
		defer func() {
			if err := c.release(); err != nil {
				logger.Warnf("operation audit database release failed (%T)", err)
			}
		}()
		locker, _ = lock.GetLockFromRuntime(rt)
	}
	interval, _ := time.ParseDuration(c.service.cfg.CleanupInterval)
	timer := time.NewTimer(interval)
	defer timer.Stop()
	for {
		select {
		case <-stop:
			waitForRequests(rt, 5*time.Second)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return c.service.Close(ctx)
		case now := <-timer.C:
			more, err := c.runCleanup(rt.AppContext(), locker, now)
			timer.Reset(nextCleanup(interval, more, err))
		}
	}
}

func nextCleanup(interval time.Duration, more bool, err error) time.Duration {
	if err != nil {
		logger.Warnf("operation audit cleanup failed (%T)", err)
	}
	if more || errors.Is(err, context.DeadlineExceeded) {
		// Yield the distributed lock between passes and avoid a tight retry loop.
		const retry = time.Second
		logger.Warnf("operation audit cleanup budget reached, backlog may remain, retrying in %s", retry)
		return retry
	}
	return interval
}

func (c *component) runCleanup(parent context.Context, locker lock.Lock, now time.Time) (bool, error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	if locker != nil {
		const key = "operation-audit-cleanup"
		acquired, err := locker.TryLock(ctx, key, time.Minute)
		if err != nil || !acquired {
			return false, err
		}
		defer func() {
			unlockCtx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if err := locker.Unlock(unlockCtx, key); err != nil {
				logger.Warnf("operation audit unlock failed (%T)", err)
			}
		}()
	}
	return c.service.cleanup(ctx, now)
}
