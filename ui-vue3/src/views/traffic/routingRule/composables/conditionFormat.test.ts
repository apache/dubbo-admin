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
import { formatRouteCondition } from './conditionFormat'

describe('formatRouteCondition', () => {
  it('joins request matches and route destinations', () => {
    expect(formatRouteCondition('application=demo', 'host=10.0.0.1')).toBe(
      'application=demo => host=10.0.0.1'
    )
  })

  it('keeps a request match without a destination', () => {
    expect(formatRouteCondition('application=demo', '')).toBe('application=demo')
  })

  it('uses a match-all condition for a destination-only route', () => {
    expect(formatRouteCondition('', 'host=10.0.0.1')).toBe('=>host=10.0.0.1')
  })

  it('skips a completely empty route', () => {
    expect(formatRouteCondition('', '')).toBeNull()
  })
})
