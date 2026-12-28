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

import type { Dayjs } from 'dayjs'
import type { AuditQuery, AuditStatus } from '@/api/service/audit'
import type { AuditSummary } from '@/api/service/audit'

export interface AuditFilters {
  actor?: string
  module?: string
  action?: string
  mesh?: string | typeof ALL_MESHES
  resourceKind?: string
  resourceName?: string
  status?: AuditStatus
  timeRange?: [Dayjs, Dayjs] | null
}

// Mesh IDs are strings. A numeric option keeps "all" distinct from every ID.
export const ALL_MESHES = 0

export const displayActor = (event: AuditSummary) => event.actorName || event.actor || '—'

// The picker displays seconds but can retain milliseconds from the system clock.
export function auditTimeRange(range: AuditFilters['timeRange']): [Dayjs, Dayjs] | undefined {
  if (range) return [range[0].startOf('second'), range[1].startOf('second')]
}

export function buildAuditQuery(filters: AuditFilters, page: number, pageSize: number) {
  const { mesh, timeRange, status, ...fields } = filters
  const params: AuditQuery = { pageOffset: (page - 1) * pageSize, pageSize }
  for (const key of Object.keys(fields) as (keyof typeof fields)[]) {
    if (fields[key]) params[key] = fields[key]
  }
  if (status) params.status = status
  if (mesh) params.mesh = mesh
  const range = auditTimeRange(timeRange)
  if (range) {
    params.startTime = range[0].toISOString()
    params.endTime = range[1].toISOString()
  }
  return { params, allMeshes: mesh === ALL_MESHES }
}

export function auditError(error: unknown, detail = false) {
  const status = (error as { status?: number } | undefined)?.status
  switch (status) {
    case 400:
      return 'invalid'
    case 403:
      return 'forbidden'
    case 404:
      return detail ? 'missing' : 'unavailable'
    case 503:
      return 'unavailable'
    default:
      return detail ? 'detailFailed' : 'loadFailed'
  }
}

export function parseSnapshot(raw?: string) {
  if (!raw) return
  try {
    const data = JSON.parse(raw)
    return {
      source: JSON.stringify(data, null, 2),
      json: true,
      truncated: data?.truncated === true,
      redacted: data?.redacted === true
    }
  } catch {
    return { source: raw, json: false, truncated: false, redacted: false }
  }
}
