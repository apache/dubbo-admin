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
import {
  CONDITION_RULE_SUFFIX,
  conditionRuleName,
  isValidConditionRuleTarget
} from './conditionRuleName'

describe('conditionRuleName', () => {
  it('names an application-scope rule after the application', () => {
    expect(conditionRuleName('application', 'demo-server')).toBe('demo-server.condition-router')
  })

  it('names a service-scope rule after the service key', () => {
    expect(conditionRuleName('service', 'greet.GreetService', '1.0.0', 'gray')).toBe(
      'greet.GreetService:1.0.0:gray.condition-router'
    )
  })

  it('always ends with the suffix the backend requires', () => {
    for (const name of [
      conditionRuleName('application', 'a'),
      conditionRuleName('service', 's', '', '')
    ]) {
      expect(name.endsWith(CONDITION_RULE_SUFFIX)).toBe(true)
    }
  })
})

describe('isValidConditionRuleTarget', () => {
  it('accepts an application or service scope with a key', () => {
    expect(isValidConditionRuleTarget('application', 'demo-server')).toBe(true)
    expect(isValidConditionRuleTarget('service', 'greet.GreetService')).toBe(true)
  })

  it('rejects a missing or unknown scope', () => {
    for (const scope of ['', undefined, null, 'instance']) {
      expect(isValidConditionRuleTarget(scope, 'demo-server')).toBe(false)
    }
  })

  it('rejects a missing or blank key', () => {
    for (const key of ['', '   ', undefined, null, 1]) {
      expect(isValidConditionRuleTarget('application', key)).toBe(false)
    }
  })
})
