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

import dayjs from 'dayjs'
import { describe, expect, it } from 'vitest'
import { ALL_MESHES, buildAuditQuery, parseSnapshot } from './auditQuery'

describe('audit query helpers', () => {
  it('serializes filters and uses zero-based offsets', () => {
    const result = buildAuditQuery(
      {
        actor: 'alice',
        module: 'traffic',
        action: 'update',
        mesh: 'mesh-a',
        resourceKind: 'ConditionRoute',
        resourceName: 'route-a',
        status: 'success',
        timeRange: [dayjs('2026-12-24T01:00:00Z'), dayjs('2026-12-24T02:00:00Z')]
      },
      3,
      15
    )
    expect(result.allMeshes).toBe(false)
    expect(result.params).toMatchObject({
      actor: 'alice',
      mesh: 'mesh-a',
      pageOffset: 30,
      pageSize: 15,
      startTime: '2026-12-24T01:00:00.000Z',
      endTime: '2026-12-24T02:00:00.000Z'
    })
  })

  it('omits mesh when all meshes is selected', () => {
    const result = buildAuditQuery({ mesh: ALL_MESHES }, 1, 15)
    expect(result.allMeshes).toBe(true)
    expect(result.params.mesh).toBeUndefined()
  })

  it('keeps malformed snapshots readable', () => {
    expect(parseSnapshot('{"enabled":true}')?.source).toContain('enabled')
    expect(parseSnapshot('plain text')?.json).toBe(false)
    expect(parseSnapshot(undefined)).toBeUndefined()
  })
})
