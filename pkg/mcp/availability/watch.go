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

package availability

import (
	"context"
	"time"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/core/logger"
	"github.com/apache/dubbo-admin/pkg/core/manager"
	"github.com/apache/dubbo-admin/pkg/mcp/repository"
)

// Watch confirms transitions even when no client is polling tools/list.
// Coalesce discovery bursts and skip store reads while the generation and
// synchronization state are unchanged. Request-time checks still run.
func (i *LiveServiceIndex) Watch(ctx context.Context, resources manager.ResourceManager, source SyncStateSource, meshes []string) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	last := make(map[string]SyncState)
	for {
		for _, mesh := range meshes {
			if ctx.Err() != nil {
				return
			}
			state := source.DiscoverySyncState(mesh)
			if previous, ok := last[mesh]; ok && previous == state {
				continue
			}
			if err := i.observePublished(resources, source, mesh); err != nil {
				logger.Sugar().Warnw("MCP availability refresh failed", "mesh", mesh, "error", err)
				continue
			}
			last[mesh] = state
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (i *LiveServiceIndex) observePublished(resources manager.ResourceManager, source SyncStateSource, mesh string) error {
	servers, err := repository.ListServers(resources, mesh)
	if err != nil {
		return err
	}
	var tools []*meshproto.MCPToolBinding
	for _, server := range servers {
		tools = append(tools, server.Spec.GetPublished().GetSnapshot().GetTools()...)
	}
	if len(tools) == 0 {
		return nil
	}
	snapshot, err := ReadSnapshot(resources, source, mesh)
	if err != nil {
		return err
	}
	i.ToolStates(mesh, tools, snapshot)
	return nil
}
