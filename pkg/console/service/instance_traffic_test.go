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
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/apache/dubbo-admin/pkg/core/audit"
	"github.com/apache/dubbo-admin/pkg/core/lock"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/core/versioning"
)

// Hold both requests at the lock boundary. Any read before acquiring the
// lock will see the same initial rule, regardless of goroutine scheduling.
type trafficTestLock struct {
	recordingLock
	attempts chan string
	proceed  chan struct{}
}

func (l *trafficTestLock) WithLock(_ context.Context, key string, _ time.Duration, fn func() error) error {
	l.attempts <- key
	<-l.proceed
	l.mu.Lock()
	defer l.mu.Unlock()
	return fn()
}

func TestConcurrentInstanceTraffic(t *testing.T) {
	const mesh, app, name = "mesh", "demo", "demo.condition-router"
	for _, mode := range []string{"distributed", "memory"} {
		t.Run(mode, func(t *testing.T) {
			ctx := setupRollbackTestEnv(t)
			require.NoError(t, UpdateInstanceTrafficStatus(ctx, mesh, app, "127.0.0.1", true))
			gate := &trafficTestLock{attempts: make(chan string, 2), proceed: make(chan struct{})}
			if mode == "distributed" {
				ctx.lockMgr = gate
			}
			ips := []string{"127.0.0.2", "127.0.0.3"}
			events := make([]audit.AuditEvent, len(ips))
			start := make(chan struct{})
			results := make(chan error, len(ips))
			for i, ip := range ips {
				go func() {
					<-start
					results <- UpdateInstanceTrafficWithAudit(ctx, mesh, app, ip, true, &events[i])
				}()
			}
			close(start)
			timeout := time.After(5 * time.Second)
			if mode == "distributed" {
				for range ips {
					select {
					case key := <-gate.attempts:
						require.Equal(t, lock.BuildConditionRuleLockKey(mesh, name), key)
					case <-timeout:
						t.Fatal("requests did not reach the rule lock")
					}
				}
				close(gate.proceed)
			}
			for range ips {
				select {
				case err := <-results:
					require.NoError(t, err)
				case <-timeout:
					t.Fatal("traffic change blocked, possible nested rule lock")
				}
			}
			for _, event := range events {
				require.Equal(t, audit.StatusSuccess, event.Status)
				require.JSONEq(t, `{"trafficDisable":false}`, event.BeforeSnapshot)
				require.JSONEq(t, `{"trafficDisable":true}`, event.AfterSnapshot)
			}
			rule, err := GetConditionRule(ctx, name, mesh)
			require.NoError(t, err)
			require.NotNil(t, rule)
			require.NotNil(t, rule.Spec)
			require.ElementsMatch(t, []string{"=>host!=127.0.0.1", "=>host!=127.0.0.2", "=>host!=127.0.0.3"}, rule.Spec.Conditions)
			history, err := ListRuleVersions(ctx, RuleRef{Kind: meshresource.ConditionRouteKind, Mesh: mesh, Name: name})
			require.NoError(t, err)
			require.Len(t, history.Items, 3)
			require.Equal(t, versioning.OperationUpdate, history.Items[0].Operation)
			require.Equal(t, versioning.OperationUpdate, history.Items[1].Operation)
			require.Equal(t, versioning.OperationCreate, history.Items[2].Operation)
		})
	}
}
