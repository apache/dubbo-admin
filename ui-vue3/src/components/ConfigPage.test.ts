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

import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, h, reactive } from 'vue'
import { message } from 'ant-design-vue'
import ConfigPage from './ConfigPage.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string) => key
  })
}))

vi.mock('ant-design-vue', async () => {
  const actual = await vi.importActual<typeof import('ant-design-vue')>('ant-design-vue')
  return {
    ...actual,
    message: {
      success: vi.fn(),
      error: vi.fn()
    }
  }
})

function createFormStub(validateFn: () => Promise<void>) {
  return defineComponent({
    name: 'AForm',
    setup(_, { slots, expose }) {
      expose({ validate: validateFn })
      return () => h('form', slots.default?.())
    }
  })
}

function createOptions() {
  return reactive({
    list: [
      {
        title: 'serviceDomain.timeout',
        key: 'timeout',
        form: { timeout: 1000 },
        submit: vi.fn().mockResolvedValue(undefined),
        reset: vi.fn()
      },
      {
        title: 'serviceDomain.retryNum',
        key: 'retryNum',
        form: { retryNum: 2 },
        submit: vi.fn().mockResolvedValue(undefined),
        reset: vi.fn()
      }
    ],
    current: [0]
  })
}

describe('ConfigPage', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('emits update:activeIndex and change when switching config tabs', async () => {
    const options = createOptions()
    const wrapper = mount(ConfigPage, {
      props: {
        activeIndex: 0,
        options
      },
      global: {
        mocks: { $t: (key: string) => key },
        stubs: {
          'a-spin': { template: '<div><slot /></div>' },
          'a-form': createFormStub(vi.fn().mockResolvedValue(undefined)),
          'a-button': { template: '<button @click="$emit(\'click\')"><slot /></button>' }
        }
      }
    })

    const navButtons = wrapper.findAll('.config-nav-item')
    expect(navButtons).toHaveLength(2)

    await navButtons[1].trigger('click')
    expect(wrapper.emitted('update:activeIndex')).toEqual([[1]])
    expect(wrapper.emitted('change')).toEqual([[1, 'retryNum']])
  })

  it('extracts Ant Design Vue form errorFields message on validation failure', async () => {
    const options = createOptions()
    const validateFn = vi.fn().mockRejectedValue({
      errorFields: [{ name: ['timeout'], errors: ['timeout must be positive'] }]
    })

    const wrapper = mount(ConfigPage, {
      props: { options },
      global: {
        mocks: { $t: (key: string) => key },
        stubs: {
          'a-spin': { template: '<div><slot /></div>' },
          'a-form': createFormStub(validateFn),
          'a-button': { template: '<button @click="$emit(\'click\')"><slot /></button>' }
        }
      }
    })

    const submitBtn = wrapper.find('.config-footer button')
    await submitBtn.trigger('click')
    await flushPromises()

    expect(message.error).toHaveBeenCalledWith(
      'configPage.submitFormCheckFailed: timeout must be positive'
    )
    expect(options.list[0].submit).not.toHaveBeenCalled()
  })

  it('disables submit and emits retry when loadError is set', async () => {
    const options = createOptions()
    const wrapper = mount(ConfigPage, {
      props: {
        options,
        loadError: 'Failed to load config'
      },
      global: {
        mocks: { $t: (key: string) => key },
        stubs: {
          'a-spin': { template: '<div><slot /></div>' },
          'a-alert': { template: '<div class="alert-stub"><slot name="action" /></div>' },
          'a-form': createFormStub(vi.fn().mockResolvedValue(undefined)),
          'a-button': {
            emits: ['click'],
            props: ['disabled'],
            template: '<button :disabled="disabled" @click="$emit(\'click\')"><slot /></button>'
          }
        }
      }
    })

    const submitBtn = wrapper.find('.config-footer button')
    expect(submitBtn.attributes('disabled')).toBeDefined()
    await submitBtn.trigger('click')
    await flushPromises()
    expect(options.list[0].submit).not.toHaveBeenCalled()

    const retryBtn = wrapper.find('.alert-stub button')
    await retryBtn.trigger('click')
    expect(wrapper.emitted('retry')).toHaveLength(1)
  })
})
