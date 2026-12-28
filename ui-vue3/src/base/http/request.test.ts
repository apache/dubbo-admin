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

import { afterEach, describe, expect, it, vi } from 'vitest'
import request from './request'
import { listAuditLogsAPI, getAuditLogAPI } from '@/api/service/audit'
vi.mock('@/router', () => ({ default: {} }))
vi.mock('@/utils/AuthUtil', () => ({ removeAuthState: vi.fn() }))
vi.mock('@/stores/mesh', () => ({ useMeshStore: () => ({ mesh: 'default' }) }))
vi.mock('ant-design-vue', () => ({ message: { error: vi.fn() } }))
const adapter = request.defaults.adapter
afterEach(() => {
  request.defaults.adapter = adapter
})
describe('mesh scope on the wire', () => {
  it('keeps the default on existing calls and honors explicit scopes', async () => {
    const urls: string[] = []
    request.defaults.adapter = async (config) => {
      urls.push(request.getUri(config))
      return { config, data: { code: 'Success' }, headers: {}, status: 200, statusText: 'OK' }
    }
    await request.get('/service/search', { params: { pageSize: 10 } })
    await listAuditLogsAPI({})
    await listAuditLogsAPI({ mesh: 'other' })
    await listAuditLogsAPI({}, true)
    await getAuditLogAPI('event', 'other')
    await getAuditLogAPI('empty', '')
    await request.get('/meshes')
    expect(urls).toEqual([
      '/api/v1/service/search?pageSize=10&mesh=default',
      '/api/v1/audit/logs?mesh=default',
      '/api/v1/audit/logs?mesh=other',
      '/api/v1/audit/logs',
      '/api/v1/audit/logs/event?mesh=other',
      '/api/v1/audit/logs/empty',
      '/api/v1/meshes?mesh=default'
    ])
  })
  it('only exposes the HTTP status when requested', async () => {
    const data = { code: 'InternalError', message: 'audit service unavailable' }
    request.defaults.adapter = async (config) =>
      Promise.reject({ config, response: { data, status: 503 } })
    await expect(listAuditLogsAPI({})).rejects.toEqual({ code: data.code, status: 503 })
    await expect(request.get('/ordinary', { silentError: true })).rejects.toEqual(data)
  })
})
