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

package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	enginecfg "github.com/apache/dubbo-admin/pkg/config/engine"
	"github.com/apache/dubbo-admin/pkg/console/auth"
	consolectx "github.com/apache/dubbo-admin/pkg/console/context"
	"github.com/apache/dubbo-admin/pkg/console/model"
)

// ListMeshes lists all registry meshes defined in config.
// When the discovery list is empty, the handler falls back to a non-mock engine entry.
func ListMeshes(ctx consolectx.Context) gin.HandlerFunc {
	return func(c *gin.Context) {
		user, authenticated := auth.PrincipalFromContext(c)
		meshes := []model.MeshResp{}
		for _, item := range ctx.Config().Discovery {
			if !traditionalAllowed(ctx.Config().Platform, item.ID, user.Subject, http.MethodGet, "") {
				continue
			}
			meshes = append(meshes, model.MeshResp{ID: item.ID, Name: item.Name, Type: string(item.Type)})
		}

		if authenticated {
			for _, target := range ctx.Config().Platform {
				if target.Allows(user.Subject, false) {
					meshes = append(meshes, model.MeshResp{ID: target.ID, Name: target.ID + " / " + target.Namespace, Type: "kubernetes"})
				}
			}
		}
		engineCfg := ctx.Config().Engine
		if len(ctx.Config().Discovery) == 0 && len(ctx.Config().Platform) == 0 && engineCfg != nil && engineCfg.Type != enginecfg.Mock {
			meshes = append(meshes, model.MeshResp{
				ID:   engineCfg.ID,
				Name: engineCfg.Name,
				Type: string(engineCfg.Type),
			})
		}

		c.JSON(http.StatusOK, model.NewSuccessResp(meshes))
	}
}
