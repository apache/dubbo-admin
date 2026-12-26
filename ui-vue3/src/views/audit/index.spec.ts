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

import { mount, flushPromises } from '@vue/test-utils'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { createI18n } from 'vue-i18n'
import { messages } from '@/base/i18n/messages'
import { listAuditLogsAPI, getAuditLogAPI } from '@/api/service/audit'
import Audit from './index.vue'

vi.mock('@/api/service/audit', () => ({ listAuditLogsAPI: vi.fn(), getAuditLogAPI: vi.fn() }))
vi.mock('@/api/service/globalSearch', () => ({ meshesSearch: async () => ({ data: [] }) }))
vi.mock('@/stores/mesh', () => ({ useMeshStore: () => ({ mesh: 'first' }) }))
const row = {
  id: 'e1',
  timestamp: '2026-01-01T10:00:00Z',
  actor: 'alice',
  actorType: 'local',
  status: 'success',
  action: 'update',
  module: 'traffic',
  mesh: 'other',
  resourceKind: 'ConditionRoute',
  resourceName: 'example',
  durationMs: 0
}
const pageInfo = { total: 20, pageSize: 15, pageOffset: 0 }
const slot = { template: '<div><slot/></div>' }
const table = {
  props: ['dataSource'],
  template: `<section><button class="next" @click="$emit('change',{pageSize:15,current:2})"/> <slot v-if="!dataSource.length" name="emptyText"/><div v-for="record in dataSource" :key="record.id"><slot v-for="key in ['status','operation']" name="bodyCell" :record="record" :column="{key}"/></div></section>`
}
function setup() {
  const i18n = createI18n({ legacy: false, locale: 'en', messages })
  return mount(Audit, {
    attachTo: document.body,
    global: {
      plugins: [i18n],
      stubs: {
        RuleDiffEditor: {
          props: ['original', 'modified'],
          template: '<pre>{{original}} → {{modified}}</pre>'
        },
        'a-select-option': true,
        'a-radio-button': true,
        'a-form': slot,
        'a-form-item': slot,
        'a-input': true,
        'a-select': true,
        'a-range-picker': true,
        'a-button': { template: '<button><slot/></button>' },
        'a-table': table,
        'a-drawer': { template: '<div class="drawer"><slot name="title"/><slot/></div>' },
        'a-alert': {
          props: ['message', 'description'],
          template: '<div>{{message}} {{description}}<slot name="action"/></div>'
        },
        'a-radio-group': true,
        'a-empty': { props: ['description'], template: '<div>{{description}}</div>' },
        'a-skeleton': true
      }
    }
  })
}
beforeEach(() => {
  vi.resetAllMocks()
  vi.mocked(listAuditLogsAPI).mockResolvedValue({
    code: 'Success',
    data: { pageInfo, list: [row, { ...row, id: 'e2', status: 'failure' }] }
  })
})
describe('Operation audit', () => {
  it('paginates and resets, and fetches details in the row mesh only on demand', async () => {
    vi.mocked(getAuditLogAPI).mockResolvedValue({
      code: 'Success',
      data: { ...row, beforeSnapshot: '{"priority":1}', afterSnapshot: '{"priority":2}' }
    })
    const wrapper = setup()
    await flushPromises()
    expect(wrapper.get('.is-active').text()).toBe('Success')
    expect(wrapper.get('.is-danger').text()).toBe('Failure')
    await wrapper.get('.next').trigger('click')
    expect(listAuditLogsAPI).toHaveBeenLastCalledWith({ pageOffset: 15, pageSize: 15 }, false)
    await wrapper.get('.filter-actions button').trigger('click')
    expect(listAuditLogsAPI).toHaveBeenLastCalledWith({ pageOffset: 0, pageSize: 15 }, false)
    expect(getAuditLogAPI).not.toHaveBeenCalled()
    await wrapper.findAll('.audit-table button')[1].trigger('click')
    await flushPromises()
    expect(getAuditLogAPI).toHaveBeenCalledWith('e1', 'other')
    expect(wrapper.text()).toContain('"priority": 1')
    expect(wrapper.text()).toContain('"priority": 2')
    wrapper.unmount()
  })
  it('shows redacted input, then replaces it with failure metadata', async () => {
    vi.mocked(getAuditLogAPI)
      .mockResolvedValueOnce({
        code: 'Success',
        data: { ...row, action: 'invoke', afterSnapshot: '{"input":"[REDACTED]"}' }
      })
      .mockResolvedValueOnce({
        code: 'Success',
        data: {
          ...row,
          id: 'e2',
          status: 'failure',
          errorMessage: 'invocation failed',
          requestID: 'req-12'
        }
      })
    const wrapper = setup()
    await flushPromises()
    await wrapper.findAll('.audit-table button')[1].trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('[REDACTED]')
    await wrapper.findAll('.audit-table button')[2].trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('invocation failed')
    expect(wrapper.text()).toContain('req-12')
    expect(wrapper.text()).not.toContain('[REDACTED]')
    wrapper.unmount()
  })
  it('keeps focus in the drawer after retrying a missing record', async () => {
    vi.mocked(getAuditLogAPI)
      .mockRejectedValueOnce({ status: 404 })
      .mockResolvedValueOnce({ code: 'Success', data: { ...row, requestID: 'req-retry' } })
    const wrapper = setup()
    await flushPromises()
    await wrapper.findAll('.audit-table button')[1].trigger('click')
    await flushPromises()
    await wrapper.get('.drawer button').trigger('click')
    await flushPromises()
    expect(document.activeElement).toBe(wrapper.get('.drawer-title').element)
    expect(wrapper.text()).toContain('req-retry')
    wrapper.unmount()
  })
  it('distinguishes unavailability from empty results and supports retry', async () => {
    vi.mocked(listAuditLogsAPI).mockRejectedValueOnce({ status: 503 })
    const wrapper = setup()
    await flushPromises()
    expect(wrapper.text()).toContain('The audit service is unavailable.')
    await wrapper.get('.audit-alert button').trigger('click')
    await flushPromises()
    expect(wrapper.find('.audit-alert').exists()).toBe(false)
    wrapper.unmount()
  })
})
