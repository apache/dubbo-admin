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

import { describe, expect, it } from 'vitest'
import { resolveActiveMesh } from './mesh'

describe('resolveActiveMesh', () => {
  it('keeps current mesh when it exists in the returned list', () => {
    const meshes = [
      { id: 'nacos2.5', name: 'nacos2.5-standalone', type: 'nacos2' },
      { id: 'zk3.6', name: 'zk-main', type: 'zookeeper' }
    ]
    expect(resolveActiveMesh('zk3.6', meshes)).toBe('zk3.6')
  })

  it('falls back to the first mesh when cached mesh is stale (e.g. removed engine id)', () => {
    const meshes = [{ id: 'nacos2.5', name: 'nacos2.5-standalone', type: 'nacos2' }]
    expect(resolveActiveMesh('default', meshes)).toBe('nacos2.5')
  })

  it('selects the first mesh when current mesh is empty', () => {
    const meshes = [{ id: 'nacos2.5', name: 'nacos2.5-standalone', type: 'nacos2' }]
    expect(resolveActiveMesh('', meshes)).toBe('nacos2.5')
  })

  it('returns empty string when mesh list is empty or nullish', () => {
    expect(resolveActiveMesh('default', [])).toBe('')
    expect(resolveActiveMesh('default', null)).toBe('')
    expect(resolveActiveMesh('default', undefined)).toBe('')
  })
})
