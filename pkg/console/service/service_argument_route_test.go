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
	"testing"

	"github.com/stretchr/testify/require"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/common/constants"
	"github.com/apache/dubbo-admin/pkg/console/model"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
)

func sampleArgumentRoute(method string) model.ServiceArgumentRoute {
	return model.ServiceArgumentRoute{
		Routes: []model.ServiceArgument{
			{
				Method: method,
				Conditions: []model.RouteCondition{
					{Index: "0", Relation: "=", Value: "vip"},
				},
				Destinations: []model.Destination{
					{
						Conditions: []model.DestinationCondition{
							{Tag: "env", Relation: "=", Value: "gray"},
						},
					},
				},
			},
		},
	}
}

func TestUpInsertServiceArgumentRouteConfig(t *testing.T) {
	req := model.BaseServiceReq{
		ServiceName: "org.apache.dubbo.samples.CommentService",
		Mesh:        "nacos2.5",
	}
	ruleName := req.ServiceKey() + constants.ConditionRuleDotSuffix

	t.Run("creates new v3.0 condition rule on first save", func(t *testing.T) {
		ctx := setupRollbackTestEnv(t)
		err := UpInsertServiceArgumentRouteConfig(ctx, req, sampleArgumentRoute("getComment"))
		require.NoError(t, err)

		saved, err := GetConditionRule(ctx, ruleName, req.Mesh)
		require.NoError(t, err)
		require.NotNil(t, saved)
		require.NotNil(t, saved.Spec)
		require.Equal(t, "v3.0", saved.Spec.ConfigVersion)
		require.Equal(t, req.ServiceName, saved.Spec.Key)
		require.Equal(t, constants.ScopeService, saved.Spec.Scope)
		require.Len(t, saved.Spec.Conditions, 1)
		require.Contains(t, saved.Spec.Conditions[0], "method=getComment")
	})

	t.Run("replaces argument conditions while preserving non-argument conditions and custom fields", func(t *testing.T) {
		ctx := setupRollbackTestEnv(t)
		existing := meshresource.NewConditionRouteResourceWithAttributes(ruleName, req.Mesh)
		existing.Spec = &meshproto.ConditionRoute{
			ConfigVersion: "v3.0",
			Priority:      10,
			Enabled:       true,
			Force:         true,
			Runtime:       false,
			Key:           req.ServiceName,
			Scope:         constants.ScopeService,
			Conditions: []string{
				"region=beijing => region=beijing",
				"method=oldMethod&arguments[0]=a => env=blue",
			},
		}
		require.NoError(t, ctx.stores[meshresource.ConditionRouteKind].Add(existing))

		err := UpInsertServiceArgumentRouteConfig(ctx, req, sampleArgumentRoute("getComment"))
		require.NoError(t, err)

		saved, err := GetConditionRule(ctx, ruleName, req.Mesh)
		require.NoError(t, err)
		require.Equal(t, int32(10), saved.Spec.Priority)
		require.True(t, saved.Spec.Force)
		require.False(t, saved.Spec.Runtime)
		require.Len(t, saved.Spec.Conditions, 2)
		require.Equal(t, "region=beijing => region=beijing", saved.Spec.Conditions[0])
		require.Contains(t, saved.Spec.Conditions[1], "method=getComment")
	})

	t.Run("handles existing rule with nil spec", func(t *testing.T) {
		ctx := setupRollbackTestEnv(t)
		existing := meshresource.NewConditionRouteResourceWithAttributes(ruleName, req.Mesh)
		existing.Spec = nil
		require.NoError(t, ctx.stores[meshresource.ConditionRouteKind].Add(existing))

		err := UpInsertServiceArgumentRouteConfig(ctx, req, sampleArgumentRoute("getComment"))
		require.NoError(t, err)

		saved, err := GetConditionRule(ctx, ruleName, req.Mesh)
		require.NoError(t, err)
		require.NotNil(t, saved.Spec)
		require.Equal(t, "v3.0", saved.Spec.ConfigVersion)
		require.Len(t, saved.Spec.Conditions, 1)
	})

	t.Run("rejects non-v3.0 configVersion without mutating rule", func(t *testing.T) {
		ctx := setupRollbackTestEnv(t)
		existing := meshresource.NewConditionRouteResourceWithAttributes(ruleName, req.Mesh)
		existing.Spec = &meshproto.ConditionRoute{
			ConfigVersion: "v3.1",
			Key:           req.ServiceName,
			Scope:         constants.ScopeService,
		}
		require.NoError(t, ctx.stores[meshresource.ConditionRouteKind].Add(existing))

		err := UpInsertServiceArgumentRouteConfig(ctx, req, sampleArgumentRoute("getComment"))
		require.Error(t, err)
		require.Contains(t, err.Error(), "v3.0")

		saved, err := GetConditionRule(ctx, ruleName, req.Mesh)
		require.NoError(t, err)
		require.Equal(t, "v3.1", saved.Spec.ConfigVersion)
		require.Empty(t, saved.Spec.Conditions)
	})

	t.Run("rejects route with empty method", func(t *testing.T) {
		ctx := setupRollbackTestEnv(t)
		err := UpInsertServiceArgumentRouteConfig(ctx, req, sampleArgumentRoute("   "))
		require.Error(t, err)
		require.Contains(t, err.Error(), "method")

		saved, getErr := GetConditionRule(ctx, ruleName, req.Mesh)
		require.NoError(t, getErr)
		require.Nil(t, saved)
	})

	t.Run("clears argument conditions when routes list is empty", func(t *testing.T) {
		ctx := setupRollbackTestEnv(t)
		existing := meshresource.NewConditionRouteResourceWithAttributes(ruleName, req.Mesh)
		existing.Spec = &meshproto.ConditionRoute{
			ConfigVersion: "v3.0",
			Key:           req.ServiceName,
			Scope:         constants.ScopeService,
			Conditions: []string{
				"region=beijing => region=beijing",
				"method=getComment&arguments[0]=vip => env=gray",
			},
		}
		require.NoError(t, ctx.stores[meshresource.ConditionRouteKind].Add(existing))

		err := UpInsertServiceArgumentRouteConfig(ctx, req, model.ServiceArgumentRoute{Routes: nil})
		require.NoError(t, err)

		saved, err := GetConditionRule(ctx, ruleName, req.Mesh)
		require.NoError(t, err)
		require.Equal(t, []string{"region=beijing => region=beijing"}, saved.Spec.Conditions)
	})
}
