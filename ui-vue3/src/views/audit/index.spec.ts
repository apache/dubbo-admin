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
import { afterEach, describe, it, expect, vi, beforeEach } from 'vitest'
import Antd, { RangePicker } from 'ant-design-vue'
import dayjs from 'dayjs'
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
  it('resets an empty page without refetching and ignores an older refresh', async () => {
    const api = vi.mocked(listAuditLogsAPI)
    const wrapper = setup()
    await flushPromises()
    await wrapper.get('.next').trigger('click')
    await flushPromises()
    const empty = { code: 'Success', data: { list: [], pageInfo: { ...pageInfo, total: 0 } } }
    let finishOldRefresh!: () => void
    api.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finishOldRefresh = () => resolve(empty)
        })
    )
    await wrapper.get('.refresh-button').trigger('click')
    await wrapper.get('.refresh-button').trigger('click')
    await flushPromises()
    finishOldRefresh()
    await flushPromises()
    expect(wrapper.find('.is-active').exists()).toBe(true)
    api.mockResolvedValueOnce(empty)
    await wrapper.get('.refresh-button').trigger('click')
    await flushPromises()
    expect(wrapper.find('.is-active').exists()).toBe(false)
    await wrapper.get('.refresh-button').trigger('click')
    expect(api.mock.calls.map(([params]) => params.pageOffset)).toEqual([0, 15, 15, 15, 15, 0])
    wrapper.unmount()
  })
})

describe('Audit filters and pagination with Ant Design Vue', () => {
  function mountPage() {
    const i18n = createI18n({ legacy: false, locale: 'en', messages })
    return mount(Audit, { attachTo: document.body, global: { plugins: [i18n, Antd] } })
  }

  beforeEach(() => {
    vi.stubGlobal('matchMedia', () => ({
      matches: false,
      addListener: vi.fn(),
      removeListener: vi.fn()
    }))
    const style = window.getComputedStyle
    vi.spyOn(window, 'getComputedStyle').mockImplementation((el) => style(el))
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('queries the seconds displayed when dates are selected from the panel', async () => {
    vi.setSystemTime(new Date(2026, 0, 12, 3, 4, 5, 678))
    const wrapper = mountPage()
    try {
      await flushPromises()
      const inputs = wrapper.findAll<HTMLInputElement>('.ant-picker input')
      await inputs[0].trigger('mousedown')
      for (const [index, date] of ['2026-01-13', '2026-01-14'].entries()) {
        await flushPromises()
        const cell = document.querySelector<HTMLElement>(`.ant-picker-cell[title="${date}"]`)!
        cell.click()
        await vi.waitFor(() => expect(inputs[index].element.value).toContain(date))
        document.querySelector<HTMLButtonElement>('.ant-picker-ok button')!.click()
      }
      await flushPromises()
      await vi.waitFor(() =>
        expect(inputs.map((input) => input.element.value)).toEqual([
          '2026-01-13 03:04:05',
          '2026-01-14 03:04:05'
        ])
      )
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(listAuditLogsAPI).toHaveBeenLastCalledWith(
        expect.objectContaining({
          startTime: dayjs('2026-01-13 03:04:05').toISOString(),
          endTime: dayjs('2026-01-14 03:04:05').toISOString()
        }),
        false
      )
    } finally {
      wrapper.unmount()
    }
  })

  it('rejects a range whose endpoints only differ by hidden milliseconds', async () => {
    const wrapper = mountPage()
    try {
      await flushPromises()
      const time = dayjs('2026-01-13 03:04:05')
      wrapper
        .getComponent(RangePicker)
        .vm.$emit('update:value', [time.millisecond(100), time.millisecond(900)])
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(wrapper.find('.time-field.ant-form-item-has-error').exists()).toBe(true)
      expect(listAuditLogsAPI).toHaveBeenCalledTimes(1)
    } finally {
      wrapper.unmount()
    }
  })

  it('reloads the last valid page after retention removes the current page', async () => {
    let total = 16
    const api = vi.mocked(listAuditLogsAPI)
    api.mockImplementation(async ({ pageOffset = 0 }) => ({
      code: 'Success',
      data: {
        pageInfo: { ...pageInfo, total, pageOffset },
        list: pageOffset < total ? [{ ...row, actor: 'actor-' + pageOffset }] : []
      }
    }))
    const wrapper = mountPage()
    try {
      await flushPromises()
      await wrapper.get('.ant-pagination-item-2').trigger('click')
      await flushPromises()
      expect(wrapper.get('.audit-table').text()).toContain('actor-15')
      total = 15
      await wrapper.get('.refresh-button').trigger('click')
      await flushPromises()
      expect(wrapper.get('.audit-table').text()).toContain('actor-0')
      expect(wrapper.get('.ant-pagination-item-active').text()).toBe('1')
      await wrapper.get('.refresh-button').trigger('click')
      expect(api.mock.calls.map(([params]) => params.pageOffset)).toEqual([0, 15, 15, 0, 0])
    } finally {
      wrapper.unmount()
    }
  })
})
