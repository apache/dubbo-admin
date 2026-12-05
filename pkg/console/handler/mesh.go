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

	"github.com/duke-git/lancet/v2/slice"
	"github.com/gin-gonic/gin"

	discoverycfg "github.com/apache/dubbo-admin/pkg/config/discovery"
	enginecfg "github.com/apache/dubbo-admin/pkg/config/engine"
	consolectx "github.com/apache/dubbo-admin/pkg/console/context"
	"github.com/apache/dubbo-admin/pkg/console/model"
)

// ListMeshes lists all registry meshes defined in config.
// When no discovery is configured, it falls back to a non-mock engine so
// runtime-only deployments remain selectable in the UI.
func ListMeshes(ctx consolectx.Context) gin.HandlerFunc {
	return func(c *gin.Context) {
		discoveries := ctx.Config().Discovery
		meshes := slice.Map(discoveries, func(index int, item *discoverycfg.Config) model.MeshResp {
			return model.MeshResp{
				ID:   item.ID,
				Name: item.Name,
				Type: string(item.Type),
			}
		})

		engineCfg := ctx.Config().Engine
		if len(meshes) == 0 && engineCfg != nil && engineCfg.Type != enginecfg.Mock {
			meshes = append(meshes, model.MeshResp{
				ID:   engineCfg.ID,
				Name: engineCfg.Name,
				Type: string(engineCfg.Type),
			})
		}

		c.JSON(http.StatusOK, model.NewSuccessResp(meshes))
	}
}
