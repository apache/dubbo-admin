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

import { flushPromises, mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import { defineComponent, ref } from 'vue'
import { HTTP_STATUS } from '@/base/http/constants'
import { useRuleYamlDetail } from './useRuleYamlDetail'

const mountComposable = (fetchDetail: (name: string) => Promise<any>) => {
  const ruleName = ref('demo.condition-router')
  let api!: ReturnType<typeof useRuleYamlDetail>
  const Wrapper = defineComponent({
    setup() {
      api = useRuleYamlDetail(ruleName, fetchDetail, (key) => key)
      return () => null
    }
  })
  const wrapper = mount(Wrapper)
  return { wrapper, ruleName, api }
}

describe('useRuleYamlDetail', () => {
  it('ignores a late initial response after rollback refresh succeeds', async () => {
    let resolveInitial: (value: unknown) => void = () => undefined
    const fetchDetail = vi
      .fn()
      .mockReturnValueOnce(new Promise((resolve) => (resolveInitial = resolve)))
      .mockResolvedValueOnce({
        code: HTTP_STATUS.SUCCESS,
        data: { key: 'demo', enabled: false }
      })

    const { api } = mountComposable(fetchDetail)
    api.handleRollbackSuccess()
    await flushPromises()

    expect(api.yamlValue.value).toContain('enabled: false')
    expect(api.canCopy.value).toBe(true)

    resolveInitial({
      code: HTTP_STATUS.SUCCESS,
      data: { key: 'demo', enabled: true }
    })
    await flushPromises()

    expect(api.yamlValue.value).toContain('enabled: false')
    expect(api.isStale.value).toBe(false)
  })

  it('marks YAML stale and disables copy when rollback refresh fails until retry succeeds', async () => {
    const fetchDetail = vi
      .fn()
      .mockResolvedValueOnce({
        code: HTTP_STATUS.SUCCESS,
        data: { key: 'demo', enabled: true }
      })
      .mockRejectedValueOnce(new Error('timeout'))
      .mockResolvedValueOnce({
        code: HTTP_STATUS.SUCCESS,
        data: { key: 'demo', enabled: false }
      })

    const { api } = mountComposable(fetchDetail)
    await flushPromises()
    expect(api.canCopy.value).toBe(true)
    expect(api.yamlValue.value).toContain('enabled: true')

    api.handleRollbackSuccess()
    expect(api.isStale.value).toBe(true)
    expect(api.canCopy.value).toBe(false)
    await flushPromises()

    expect(api.loadError.value).toBe('timeout')
    expect(api.isStale.value).toBe(true)
    expect(api.canCopy.value).toBe(false)

    await api.loadDetail()
    expect(api.loadError.value).toBe('')
    expect(api.isStale.value).toBe(false)
    expect(api.canCopy.value).toBe(true)
    expect(api.yamlValue.value).toContain('enabled: false')
  })
})
