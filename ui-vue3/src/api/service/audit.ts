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

import request from '@/base/http/request'

export type AuditStatus = 'success' | 'failure'

export interface AuditSummary {
  id: string
  timestamp: string
  actor: string
  actorName?: string
  actorType: string
  module: string
  action: string
  mesh: string
  resourceKind: string
  resourceName: string
  status: string
  durationMs: number
}

export interface AuditEvent extends AuditSummary {
  beforeSnapshot?: string
  afterSnapshot?: string
  errorMessage?: string
  clientIP?: string
  requestID?: string
}

export interface AuditQuery {
  actor?: string
  module?: string
  action?: string
  mesh?: string
  resourceKind?: string
  resourceName?: string
  status?: AuditStatus
  startTime?: string
  endTime?: string
  pageOffset?: number
  pageSize?: number
}

export interface AuditPageInfo {
  total: number
  pageSize: number
  pageOffset: number
}

export interface AuditPage {
  list: AuditSummary[]
  pageInfo: AuditPageInfo
}

const auditRequestOptions = { silentError: true, includeHttpStatus: true }

export const listAuditLogsAPI = (
  params: AuditQuery,
  skipDefaultMesh = false
): Promise<{ code: string; data: AuditPage }> =>
  request({
    url: '/audit/logs',
    method: 'get',
    params,
    ...auditRequestOptions,
    ...(skipDefaultMesh ? { skipMeshInjection: true } : {})
  })

export const getAuditLogAPI = (
  id: string,
  mesh: string
): Promise<{ code: string; data: AuditEvent }> =>
  request({
    url: `/audit/logs/${encodeURIComponent(id)}`,
    method: 'get',
    params: mesh ? { mesh } : {},
    skipMeshInjection: true,
    ...auditRequestOptions
  })
