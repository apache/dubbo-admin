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

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import Antd, { Select } from 'ant-design-vue'
import { defineComponent, h } from 'vue'
import en from '@/base/i18n/en'
import { AIAPIError, aiMemoryService, type ExplicitMemory } from '@/api/service/aiMemory'
import MemoryEditor from '../MemoryEditor.vue'
import MemoryPanel from '../MemoryPanel.vue'
import MemoryMatchSelector from '../MemoryMatchSelector.vue'

vi.mock('@/api/service/aiMemory', async (original) => {
  const actual = await original<typeof import('@/api/service/aiMemory')>()
  return {
    ...actual,
    aiMemoryService: {
      list: vi.fn(),
      save: vi.fn(),
      options: vi.fn(),
      delete: vi.fn(),
      clear: vi.fn(),
      setEnabled: vi.fn()
    }
  }
})
const settings = { generation: 2, state_version: 3, enabled: true }
const options = {
  projects: [{ id: 'project-a' }],
  task_types: ['diagnosis', 'configuration', 'inspection']
}
const record: ExplicitMemory = {
  id: 'memory-1',
  memory_type: 'preference',
  fact_key: 'response.language',
  value: '<script>old</script>',
  applicability: {},
  status: 'confirmed',
  version: 4,
  provenance: 'explicit',
  source_session_id: 'session-source',
  updated_at: new Date().toISOString(),
  expires_at: '2020-01-01T00:00:00Z'
}
let wrapper: VueWrapper
const ModalStub = defineComponent({
  name: 'AModal',
  props: ['open'],
  emits: ['cancel', 'ok'],
  setup:
    (props, { slots }) =>
    () =>
      props.open ? h('section', slots.default?.()) : null
})
function globalOptions() {
  return {
    plugins: [Antd, createI18n({ legacy: false, locale: 'en', messages: { en } })],
    stubs: { 'a-modal': ModalStub }
  }
}
beforeEach(() => {
  vi.clearAllMocks()
  vi.stubGlobal(
    'matchMedia',
    vi.fn(() => ({ matches: false, addListener: vi.fn(), removeListener: vi.fn() }))
  )
  vi.spyOn(aiMemoryService, 'list').mockResolvedValue({ ...settings, records: [record] })
  vi.spyOn(aiMemoryService, 'options').mockResolvedValue(options as never)
})
afterEach(() => {
  wrapper?.unmount()
  document.body.innerHTML = ''
  vi.unstubAllGlobals()
})

describe('Memory editor', () => {
  it('maps business categories to typed applicability, requiring a project', async () => {
    wrapper = mount(MemoryEditor, {
      props: { settings, options: options as never },
      global: globalOptions()
    })
    await wrapper.findComponent(Select).vm.$emit('update:value', 'background')
    await flushPromises()
    await wrapper.find('textarea').setValue('project context')
    await wrapper.find('form').trigger('submit')
    expect(aiMemoryService.save).not.toHaveBeenCalled()
    await wrapper.findAllComponents(Select)[1].vm.$emit('update:value', 'project-a')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(aiMemoryService.save).toHaveBeenCalledWith(
      {
        generation: 2,
        state_version: 3,
        scope_type: 'user',
        memory_type: 'task_context',
        fact_key: 'project.background',
        value: 'project context',
        applicability: { projectRef: 'project-a' },
        expires_at: null
      },
      undefined
    )
  })
  it('uses the original record and control versions and preserves a conflicting draft', async () => {
    vi.mocked(aiMemoryService.save).mockRejectedValue(
      new AIAPIError('MEMORY_VERSION_CONFLICT', 409)
    )
    wrapper = mount(MemoryEditor, {
      props: { settings, options: options as never, record },
      global: globalOptions()
    })
    await wrapper.find('input[type="datetime-local"]').setValue('')
    await wrapper.find('textarea').setValue('my corrected draft')
    await wrapper.setProps({ settings: { ...settings, generation: 9 } })
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(aiMemoryService.save).toHaveBeenCalledWith(
      expect.objectContaining({
        generation: 2,
        state_version: 3,
        version: 4,
        value: 'my corrected draft'
      }),
      'memory-1'
    )
    expect(wrapper.find('textarea').element.value).toBe('my corrected draft')
    expect(wrapper.emitted('stale')).toHaveLength(1)
    expect(wrapper.find('[data-testid="memory-save"]').attributes('disabled')).toBeDefined()
    expect(wrapper.text()).toContain('Your draft is preserved')
  })
  it('fixes read-only diagnosis to the supported value and task', async () => {
    wrapper = mount(MemoryEditor, {
      props: { settings, options: options as never },
      global: globalOptions()
    })
    await wrapper.findComponent(Select).vm.$emit('update:value', 'readOnly')
    await flushPromises()
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(aiMemoryService.save).toHaveBeenCalledWith(
      expect.objectContaining({
        value: 'true',
        fact_key: 'diagnostic.read_only',
        applicability: { taskType: 'diagnosis' }
      }),
      undefined
    )
  })
})
describe('Memory panel', () => {
  it('blocks editing unavailable sources but allows confirmed deletion', async () => {
    vi.mocked(aiMemoryService.list).mockResolvedValue({
      ...settings,
      records: [{ ...record, status: 'source_unavailable', value: '' }]
    })
    wrapper = mount(MemoryPanel, {
      props: { open: true, options: options as never },
      global: globalOptions()
    })
    await flushPromises()
    expect(wrapper.text()).toContain('Source conversation unavailable; content hidden')
    const edit = wrapper.find('[data-testid="memory-edit"]')
    expect(edit.attributes('disabled')).toBeDefined()
    await edit.trigger('click')
    expect(wrapper.findComponent(MemoryEditor).exists()).toBe(false)
    expect(aiMemoryService.save).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="memory-delete"]').attributes('disabled')).toBeUndefined()
    await wrapper.find('[data-testid="memory-delete"]').trigger('click')
    expect(aiMemoryService.delete).not.toHaveBeenCalled()
    await wrapper.findAllComponents(ModalStub).at(-1)!.vm.$emit('ok')
    await flushPromises()
    expect(aiMemoryService.delete).toHaveBeenCalledWith(record.id, settings, record.version)
  })

  it('allows editing an expired memory whose source is available', async () => {
    wrapper = mount(MemoryPanel, {
      props: { open: true, options: options as never },
      global: globalOptions()
    })
    await flushPromises()
    expect(wrapper.find('[data-testid="memory-edit"]').attributes('disabled')).toBeUndefined()
    await wrapper.find('[data-testid="memory-edit"]').trigger('click')
    expect(wrapper.findComponent(MemoryEditor).exists()).toBe(true)
  })

  it('restores a conflicting draft and retries only with an explicitly accepted baseline', async () => {
    const latestSettings = { generation: 9, state_version: 10, enabled: true }
    const latestRecord = { ...record, value: 'latest server value', version: 5 }
    vi.mocked(aiMemoryService.list)
      .mockResolvedValueOnce({ ...settings, records: [record] })
      .mockResolvedValue({ ...latestSettings, records: [latestRecord] })
    vi.mocked(aiMemoryService.save)
      .mockRejectedValueOnce(new AIAPIError('MEMORY_VERSION_CONFLICT', 409))
      .mockResolvedValue(latestRecord)
    wrapper = mount(MemoryPanel, {
      props: { open: true, options: options as never },
      global: globalOptions()
    })
    await flushPromises()
    await wrapper.find('[data-testid="memory-edit"]').trigger('click')
    await wrapper.find('input[type="datetime-local"]').setValue('')
    await wrapper.find('textarea').setValue('my corrected draft')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(wrapper.find('[data-testid="memory-retry-latest"]').exists()).toBe(true)

    const cancel = wrapper
      .findComponent(MemoryEditor)
      .findAll('button')
      .find((button) => button.text() === 'Cancel')
    await cancel!.trigger('click')
    expect(wrapper.findComponent(MemoryEditor).exists()).toBe(false)
    await wrapper.find('[data-testid="memory-edit"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('textarea').element.value).toBe('my corrected draft')

    await wrapper.find('[data-testid="memory-retry-latest"]').trigger('click')
    expect(wrapper.find('[data-testid="memory-save"]').attributes('disabled')).toBeUndefined()
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(aiMemoryService.save).toHaveBeenLastCalledWith(
      expect.objectContaining({
        generation: 9,
        state_version: 10,
        version: 5,
        value: 'my corrected draft'
      }),
      'memory-1'
    )
  })

  it('starts a fresh refresh when a conflict draft is reopened during a pending refresh', async () => {
    const latestSettings = { generation: 9, state_version: 10, enabled: true }
    const latestRecord = { ...record, value: 'latest server value', version: 5 }
    let rejectStaleRefresh!: (reason: AIAPIError) => void
    vi.mocked(aiMemoryService.list)
      .mockResolvedValueOnce({ ...settings, records: [record] })
      .mockReturnValueOnce(
        new Promise<Awaited<ReturnType<typeof aiMemoryService.list>>>((_, reject) => {
          rejectStaleRefresh = reject
        })
      )
      .mockResolvedValue({ ...latestSettings, records: [latestRecord] })
    vi.mocked(aiMemoryService.save)
      .mockRejectedValueOnce(new AIAPIError('MEMORY_VERSION_CONFLICT', 409))
      .mockResolvedValue(latestRecord)
    wrapper = mount(MemoryPanel, {
      props: { open: true, options: options as never },
      global: globalOptions()
    })
    await flushPromises()
    await wrapper.find('[data-testid="memory-edit"]').trigger('click')
    await wrapper.find('input[type="datetime-local"]').setValue('')
    await wrapper.find('textarea').setValue('draft survives reopen')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(wrapper.find('[data-testid="memory-retry-latest"]').attributes('disabled')).toBeDefined()

    const cancel = wrapper
      .findComponent(MemoryEditor)
      .findAll('button')
      .find((button) => button.text() === 'Cancel')
    await cancel!.trigger('click')
    rejectStaleRefresh(new AIAPIError('MEMORY_UNAVAILABLE', 503))
    await flushPromises()
    await wrapper.find('[data-testid="memory-edit"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('textarea').element.value).toBe('draft survives reopen')

    const retry = wrapper.find('[data-testid="memory-retry-latest"]')
    expect(retry.attributes('disabled')).toBeUndefined()
    await retry.trigger('click')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(aiMemoryService.save).toHaveBeenLastCalledWith(
      expect.objectContaining({
        generation: 9,
        state_version: 10,
        version: 5,
        value: 'draft survives reopen'
      }),
      'memory-1'
    )
  })

  it('recovers from a failed refresh without losing the draft', async () => {
    const latestSettings = { generation: 9, state_version: 10, enabled: true }
    const latestRecord = { ...record, value: 'latest server value', version: 5 }
    vi.mocked(aiMemoryService.list)
      .mockResolvedValueOnce({ ...settings, records: [record] })
      .mockRejectedValueOnce(new AIAPIError('MEMORY_UNAVAILABLE', 503))
      .mockResolvedValue({ ...latestSettings, records: [latestRecord] })
    vi.mocked(aiMemoryService.save)
      .mockRejectedValueOnce(new AIAPIError('MEMORY_VERSION_CONFLICT', 409))
      .mockResolvedValue(latestRecord)
    wrapper = mount(MemoryPanel, {
      props: { open: true, options: options as never },
      global: globalOptions()
    })
    await flushPromises()
    await wrapper.find('[data-testid="memory-edit"]').trigger('click')
    await wrapper.find('input[type="datetime-local"]').setValue('')
    await wrapper.find('textarea').setValue('draft survives failed refresh')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(wrapper.text()).toContain('Memory storage is unavailable')

    await wrapper.find('[data-testid="memory-retry-refresh"]').trigger('click')
    await flushPromises()
    const retry = wrapper.find('[data-testid="memory-retry-latest"]')
    expect(retry.attributes('disabled')).toBeUndefined()
    await retry.trigger('click')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(aiMemoryService.save).toHaveBeenLastCalledWith(
      expect.objectContaining({
        generation: 9,
        state_version: 10,
        version: 5,
        value: 'draft survives failed refresh'
      }),
      'memory-1'
    )
  })

  it('refreshes and retries a conflicting new draft with the latest settings', async () => {
    const latestSettings = { generation: 9, state_version: 10, enabled: true }
    vi.mocked(aiMemoryService.list)
      .mockResolvedValueOnce({ ...settings, records: [record] })
      .mockResolvedValue({ ...latestSettings, records: [record] })
    vi.mocked(aiMemoryService.save)
      .mockRejectedValueOnce(new AIAPIError('MEMORY_VERSION_CONFLICT', 409))
      .mockResolvedValue(record)
    wrapper = mount(MemoryPanel, {
      props: { open: true, options: options as never },
      global: globalOptions()
    })
    await flushPromises()
    await wrapper.find('[data-testid="memory-add"]').trigger('click')
    await wrapper.find('textarea').setValue('new draft survives conflict')
    await wrapper.find('form').trigger('submit')
    await flushPromises()

    const retry = wrapper.find('[data-testid="memory-retry-latest"]')
    expect(retry.exists()).toBe(true)
    expect(retry.attributes('disabled')).toBeUndefined()
    await retry.trigger('click')
    expect(wrapper.find('textarea').element.value).toBe('new draft survives conflict')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(aiMemoryService.save).toHaveBeenLastCalledWith(
      expect.objectContaining({
        generation: 9,
        state_version: 10,
        value: 'new draft survives conflict'
      }),
      undefined
    )
  })

  it('discards a conflicting new draft instead of restoring it on reopen', async () => {
    vi.mocked(aiMemoryService.save).mockRejectedValue(
      new AIAPIError('MEMORY_VERSION_CONFLICT', 409)
    )
    wrapper = mount(MemoryPanel, {
      props: { open: true, options: options as never },
      global: globalOptions()
    })
    await flushPromises()
    await wrapper.find('[data-testid="memory-add"]').trigger('click')
    await wrapper.find('textarea').setValue('draft to discard')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    await wrapper.find('[data-testid="memory-discard-draft"]').trigger('click')
    expect(wrapper.findComponent(MemoryEditor).exists()).toBe(false)

    await wrapper.find('[data-testid="memory-add"]').trigger('click')
    expect(wrapper.find('textarea').element.value).toBe('')
    expect(wrapper.find('[data-testid="memory-discard-draft"]').exists()).toBe(false)
  })

  it('loads later pages until a conflicting record has a fresh version', async () => {
    const latestRecord = { ...record, value: 'latest server value', version: 5 }
    const otherRecord = { ...record, id: 'memory-other' }
    vi.mocked(aiMemoryService.list)
      .mockResolvedValueOnce({ ...settings, records: [record] })
      .mockResolvedValueOnce({ ...settings, records: [otherRecord], next_cursor: 'page-2' })
      .mockResolvedValue({ ...settings, records: [latestRecord] })
    vi.mocked(aiMemoryService.save)
      .mockRejectedValueOnce(new AIAPIError('MEMORY_VERSION_CONFLICT', 409))
      .mockResolvedValue(latestRecord)
    wrapper = mount(MemoryPanel, {
      props: { open: true, options: options as never },
      global: globalOptions()
    })
    await flushPromises()
    await wrapper.find('[data-testid="memory-edit"]').trigger('click')
    await wrapper.find('input[type="datetime-local"]').setValue('')
    await wrapper.find('textarea').setValue('draft after paginated refresh')
    await wrapper.find('form').trigger('submit')
    await flushPromises()

    expect(aiMemoryService.list).toHaveBeenCalledTimes(3)
    expect(aiMemoryService.list).toHaveBeenLastCalledWith('page-2')
    const retry = wrapper.find('[data-testid="memory-retry-latest"]')
    expect(retry.attributes('disabled')).toBeUndefined()
    await retry.trigger('click')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(aiMemoryService.save).toHaveBeenLastCalledWith(
      expect.objectContaining({ version: 5, value: 'draft after paginated refresh' }),
      record.id
    )
  })

  it('marks a conflicting draft as missing when the record was deleted', async () => {
    vi.mocked(aiMemoryService.list)
      .mockResolvedValueOnce({ ...settings, records: [record] })
      .mockResolvedValue({ ...settings, records: [] })
    vi.mocked(aiMemoryService.save).mockRejectedValue(
      new AIAPIError('MEMORY_VERSION_CONFLICT', 409)
    )
    wrapper = mount(MemoryPanel, {
      props: { open: true, options: options as never },
      global: globalOptions()
    })
    await flushPromises()
    await wrapper.find('[data-testid="memory-edit"]').trigger('click')
    await wrapper.find('input[type="datetime-local"]').setValue('')
    await wrapper.find('form').trigger('submit')
    await flushPromises()

    expect(wrapper.text()).toContain('This memory was deleted')
    expect(wrapper.find('[data-testid="memory-retry-latest"]').exists()).toBe(false)
    await wrapper.find('[data-testid="memory-discard-draft"]').trigger('click')
    expect(wrapper.findComponent(MemoryEditor).exists()).toBe(false)
  })

  it('does not retry a conflicting record whose source became unavailable', async () => {
    const unavailable = { ...record, status: 'source_unavailable', value: '', version: 5 }
    vi.mocked(aiMemoryService.list)
      .mockResolvedValueOnce({ ...settings, records: [record] })
      .mockResolvedValue({ ...settings, records: [unavailable] })
    vi.mocked(aiMemoryService.save).mockRejectedValue(
      new AIAPIError('MEMORY_VERSION_CONFLICT', 409)
    )
    wrapper = mount(MemoryPanel, {
      props: { open: true, options: options as never },
      global: globalOptions()
    })
    await flushPromises()
    await wrapper.find('[data-testid="memory-edit"]').trigger('click')
    await wrapper.find('input[type="datetime-local"]').setValue('')
    await wrapper.find('form').trigger('submit')
    await flushPromises()

    expect(wrapper.text()).toContain('Source conversation unavailable; content hidden')
    expect(wrapper.find('[data-testid="memory-retry-latest"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="memory-discard-draft"]').exists()).toBe(true)
  })

  it('recovers a disabled conflict draft after memory is re-enabled', async () => {
    const disabledSettings = { ...settings, state_version: 4, enabled: false }
    const enabledSettings = { ...settings, state_version: 5, enabled: true }
    vi.mocked(aiMemoryService.list)
      .mockResolvedValueOnce({ ...settings, records: [record] })
      .mockResolvedValueOnce({ ...disabledSettings, records: [record] })
      .mockResolvedValue({ ...enabledSettings, records: [record] })
    vi.mocked(aiMemoryService.save)
      .mockRejectedValueOnce(new AIAPIError('MEMORY_DISABLED', 409))
      .mockResolvedValue(record)
    vi.mocked(aiMemoryService.setEnabled).mockResolvedValue(enabledSettings)
    wrapper = mount(MemoryPanel, {
      props: { open: true, options: options as never },
      global: globalOptions()
    })
    await flushPromises()
    await wrapper.find('[data-testid="memory-edit"]').trigger('click')
    await wrapper.find('input[type="datetime-local"]').setValue('')
    await wrapper.find('textarea').setValue('draft survives re-enable')
    await wrapper.find('form').trigger('submit')
    await flushPromises()

    expect(wrapper.find('[data-testid="memory-retry-latest"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="memory-discard-draft"]').exists()).toBe(true)
    const cancel = wrapper
      .findComponent(MemoryEditor)
      .findAll('button')
      .find((button) => button.text() === 'Cancel')
    await cancel!.trigger('click')
    await wrapper.find('[data-testid="memory-toggle"]').trigger('click')
    await wrapper.findAllComponents(ModalStub).at(-1)!.vm.$emit('ok')
    await flushPromises()

    await wrapper.find('[data-testid="memory-edit"]').trigger('click')
    await flushPromises()
    const retry = wrapper.find('[data-testid="memory-retry-latest"]')
    expect(retry.attributes('disabled')).toBeUndefined()
    await retry.trigger('click')
    expect(wrapper.find('textarea').element.value).toBe('draft survives re-enable')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(aiMemoryService.save).toHaveBeenLastCalledWith(
      expect.objectContaining({ state_version: 5, value: 'draft survives re-enable' }),
      record.id
    )
  })

  it('refreshes a not-found conflict draft after reopen and allows discarding it', async () => {
    vi.mocked(aiMemoryService.list)
      .mockResolvedValueOnce({ ...settings, records: [record] })
      .mockRejectedValueOnce(new AIAPIError('MEMORY_UNAVAILABLE', 503))
      .mockResolvedValue({ ...settings, records: [] })
    vi.mocked(aiMemoryService.save).mockRejectedValue(new AIAPIError('MEMORY_NOT_FOUND', 404))
    wrapper = mount(MemoryPanel, {
      props: { open: true, options: options as never },
      global: globalOptions()
    })
    await flushPromises()
    await wrapper.find('[data-testid="memory-edit"]').trigger('click')
    await wrapper.find('input[type="datetime-local"]').setValue('')
    await wrapper.find('form').trigger('submit')
    await flushPromises()

    expect(wrapper.find('[data-testid="memory-retry-refresh"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="memory-discard-draft"]').exists()).toBe(true)
    const cancel = wrapper
      .findComponent(MemoryEditor)
      .findAll('button')
      .find((button) => button.text() === 'Cancel')
    await cancel!.trigger('click')
    await wrapper.find('[data-testid="memory-edit"]').trigger('click')
    await flushPromises()

    expect(aiMemoryService.list).toHaveBeenCalledTimes(3)
    expect(wrapper.text()).toContain('This memory was deleted')
    expect(wrapper.find('[data-testid="memory-retry-latest"]').exists()).toBe(false)
    await wrapper.find('[data-testid="memory-discard-draft"]').trigger('click')
    expect(wrapper.findComponent(MemoryEditor).exists()).toBe(false)
  })

  it('clears a load error after a later refresh succeeds', async () => {
    vi.mocked(aiMemoryService.list)
      .mockRejectedValueOnce(new AIAPIError('MEMORY_UNAVAILABLE', 503))
      .mockResolvedValueOnce({ ...settings, records: [record] })
    wrapper = mount(MemoryPanel, {
      props: { open: true, options: options as never },
      global: globalOptions()
    })
    await flushPromises()
    expect(wrapper.text()).toContain('Memory storage is unavailable')
    await wrapper.find('[data-testid="memory-refresh"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).not.toContain('Memory storage is unavailable')
    expect(wrapper.find('[data-testid="memory-record"]').exists()).toBe(true)
  })

  it('keeps a mutation error visible when the follow-up refresh succeeds', async () => {
    vi.mocked(aiMemoryService.delete).mockRejectedValue(
      new AIAPIError('MEMORY_VERSION_CONFLICT', 409)
    )
    wrapper = mount(MemoryPanel, {
      props: { open: true, options: options as never },
      global: globalOptions()
    })
    await flushPromises()
    await wrapper.find('[data-testid="memory-delete"]').trigger('click')
    await wrapper.findAllComponents(ModalStub).at(-1)!.vm.$emit('ok')
    await flushPromises()
    expect(wrapper.text()).toContain('Memory changed elsewhere')
    expect(wrapper.find('[data-testid="memory-record"]').exists()).toBe(true)
  })

  it('displays escaped content, provenance and expiry, and deletes only after confirmation', async () => {
    wrapper = mount(MemoryPanel, {
      props: { open: true, options: options as never },
      global: globalOptions()
    })
    await flushPromises()
    expect(wrapper.text()).toContain('<script>old</script>')
    expect(wrapper.find('script').exists()).toBe(false)
    expect(wrapper.text()).toContain('Expired')
    expect(wrapper.text()).toContain('session-source')
    await wrapper.find('[data-testid="memory-delete"]').trigger('click')
    expect(aiMemoryService.delete).not.toHaveBeenCalled()
    const confirmation = wrapper.findAllComponents(ModalStub).at(-1)!
    await confirmation.vm.$emit('cancel')
    expect(aiMemoryService.delete).not.toHaveBeenCalled()
    await wrapper.find('[data-testid="memory-delete"]').trigger('click')
    await confirmation.vm.$emit('ok')
    await flushPromises()
    expect(aiMemoryService.delete).toHaveBeenCalledWith('memory-1', settings, 4)
  })
  it('loads bounded pages and confirms user-wide disable and clear', async () => {
    vi.mocked(aiMemoryService.list).mockResolvedValueOnce({
      ...settings,
      records: [record],
      next_cursor: 'page-2'
    })
    wrapper = mount(MemoryPanel, {
      props: { open: true, options: options as never },
      global: globalOptions()
    })
    await flushPromises()
    await wrapper.find('[data-testid="memory-more"]').trigger('click')
    await flushPromises()
    expect(aiMemoryService.list).toHaveBeenLastCalledWith('page-2')
    expect(wrapper.findAll('[data-testid="memory-record"]')).toHaveLength(1)
    await wrapper.find('[data-testid="memory-toggle"]').trigger('click')
    expect(aiMemoryService.setEnabled).not.toHaveBeenCalled()
    await wrapper.findAllComponents(ModalStub).at(-1)!.vm.$emit('ok')
    await flushPromises()
    expect(aiMemoryService.setEnabled).toHaveBeenCalledWith(settings, false)
    await wrapper.find('[data-testid="memory-clear"]').trigger('click')
    await wrapper.findAllComponents(ModalStub).at(-1)!.vm.$emit('ok')
    await flushPromises()
    expect(aiMemoryService.clear).toHaveBeenCalledWith(settings)
  })
})
describe('Matching selection', () => {
  it('clears stale selection when authorized options cannot be loaded', async () => {
    vi.mocked(aiMemoryService.options).mockRejectedValue(
      new AIAPIError('AUTHENTICATION_REQUIRED', 401)
    )
    wrapper = mount(MemoryMatchSelector, {
      props: { active: true, modelValue: { projectRef: 'old-project' } },
      global: globalOptions()
    })
    await flushPromises()
    expect(wrapper.emitted('update:modelValue')).toEqual([[{}]])
    expect(wrapper.emitted('invalidated')).toHaveLength(1)
    expect(wrapper.text()).toContain('Sign in again')
    expect(wrapper.findComponent(Select).props('disabled')).toBe(true)
  })
})

describe('Memory edits retain scope and expiry', () => {
  it.each([
    ['background', true],
    ['priority', true],
    ['background', false],
    ['priority', false]
  ] as const)(
    'keeps a cleared optional scope for %s after a version conflict (reopen=%s)',
    async (kind, reopen) => {
      const memory: ExplicitMemory = {
        ...record,
        ...(kind === 'background'
          ? { memory_type: 'task_context' as const, fact_key: 'project.background' }
          : { memory_type: 'diagnostic_constraint' as const, fact_key: 'diagnostic.priority' }),
        applicability: { projectRef: 'project-a', taskType: 'diagnosis' },
        expires_at: null,
        value: 'Original'
      }
      const latest = { ...memory, version: 5, value: 'Changed elsewhere' }
      vi.mocked(aiMemoryService.list)
        .mockResolvedValueOnce({ ...settings, records: [memory] })
        .mockResolvedValue({ ...settings, records: [latest] })
      const write = vi
        .mocked(aiMemoryService.save)
        .mockReset()
        .mockRejectedValueOnce(new AIAPIError('MEMORY_VERSION_CONFLICT', 409))
        .mockResolvedValue(latest)
      wrapper = mount(MemoryPanel, {
        props: { open: true, options: options as never },
        global: globalOptions()
      })
      await flushPromises()
      const edit = async () => {
        await wrapper.get('[data-testid="memory-edit"]').trigger('click')
        await flushPromises()
      }
      await edit()
      const scope = kind === 'background' ? { projectRef: 'project-a' } : { taskType: 'diagnosis' }
      wrapper
        .findComponent(MemoryEditor)
        .findAllComponents(Select)
        [kind === 'background' ? 2 : 1].vm.$emit('update:value', undefined)
      await wrapper.get('textarea').setValue('My edit')
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(write.mock.calls[0][0].applicability).toEqual(scope)
      if (reopen) {
        const cancel = wrapper
          .findComponent(MemoryEditor)
          .findAll('button')
          .find((btn) => btn.text() === 'Cancel')
        await cancel!.trigger('click')
        await edit()
      }
      await wrapper.get('[data-testid="memory-retry-latest"]').trigger('click')
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(write.mock.calls[1][0]).toMatchObject({ value: 'My edit', version: 5 })
      expect(write.mock.calls[1][0].applicability).toEqual(scope)
    }
  )
  it.each([47, 0])(
    'retains the exact expiry on a value-only edit (seconds=%i)',
    async (seconds) => {
      const expires_at = new Date(Date.UTC(2099, 3, 1, 3, 20, seconds)).toISOString()
      const write = vi.mocked(aiMemoryService.save).mockReset().mockResolvedValue(record)
      wrapper = mount(MemoryEditor, {
        props: { record: { ...record, expires_at }, settings, options: options as never },
        global: globalOptions()
      })
      await wrapper.get('textarea').setValue('New text only')
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(Date.parse(write.mock.calls[0][0].expires_at!)).toBe(Date.parse(expires_at))
    }
  )
})

it('uses the original seconds to validate an unchanged expiry within the current minute', async () => {
  vi.useFakeTimers({ toFake: ['Date'] })
  try {
    vi.setSystemTime(new Date('2099-04-01T03:20:10Z'))
    const expires_at = '2099-04-01T03:20:47Z'
    const write = vi.mocked(aiMemoryService.save).mockReset().mockResolvedValue(record)
    wrapper = mount(MemoryEditor, {
      props: { record: { ...record, expires_at }, settings, options: options as never },
      global: globalOptions()
    })
    await wrapper.get('textarea').setValue('Still valid')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(write.mock.calls[0][0].expires_at).toBe(expires_at)
  } finally {
    vi.useRealTimers()
  }
})
