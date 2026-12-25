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
import { message } from 'ant-design-vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import ChatInput from '../ChatInput.vue'
import { DEFAULT_AI_CHAT_LABELS } from '../types'

const ButtonStub = {
  name: 'AButton',
  emits: ['click'],
  template: '<button type="button" @click="$emit(\'click\')"><slot /></button>'
}

describe('ChatInput request budget', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('preserves oversized input and blocks both click and Enter submission', async () => {
    const warning = vi.spyOn(message, 'warning').mockImplementation(() => undefined as never)
    const wrapper = mount(ChatInput, {
      props: {
        messages: [],
        isLoading: false,
        labels: DEFAULT_AI_CHAT_LABELS,
        showHistory: false,
        maxRequestBytes: 8
      },
      global: {
        stubs: {
          'a-button': ButtonStub
        }
      }
    })
    const textarea = wrapper.find('textarea')
    await textarea.setValue('123456789')
    await wrapper.find('button').trigger('click')
    await textarea.trigger('keydown', { key: 'Enter', shiftKey: false })
    await flushPromises()

    expect(wrapper.emitted('sendMessage')).toBeUndefined()
    expect(wrapper.emitted('keydown')).toBeUndefined()
    expect(textarea.element.value).toBe('123456789')
    expect(warning).toHaveBeenCalled()
    expect(warning).toHaveBeenCalledWith(DEFAULT_AI_CHAT_LABELS.messageTooLarge)
  })

  it('does not forward Enter while an IME is confirming a candidate', async () => {
    const wrapper = mount(ChatInput, {
      props: { messages: [], showHistory: false, isLoading: false, labels: DEFAULT_AI_CHAT_LABELS },
      global: { stubs: { 'a-button': true } }
    })
    const field = wrapper.get('textarea')
    await field.setValue('检查实例')
    field.element.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', isComposing: true }))
    field.element.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', keyCode: 229 }))
    expect(wrapper.emitted('keydown')).toBeUndefined()
    await field.trigger('keydown', { key: 'Enter' })
    expect(wrapper.emitted('keydown')).toHaveLength(1)
    wrapper.unmount()
  })
})

it('rejects escaped JSON that would exceed the limit without clearing the draft', async () => {
  const warn = vi.spyOn(message, 'warning').mockImplementation(() => undefined as never)
  const wrapper = mount(ChatInput, {
    props: {
      messages: [],
      showHistory: false,
      isLoading: false,
      labels: DEFAULT_AI_CHAT_LABELS,
      maxRequestBytes: 8
    },
    global: { stubs: { 'a-button': { template: '<button><slot /></button>' } } }
  })
  try {
    const field = wrapper.get('textarea')
    const text = 'a\n"\\'
    await field.setValue(text)
    await wrapper.get('button').trigger('click')
    expect(wrapper.emitted('sendMessage')).toBeUndefined()
    await field.trigger('keydown', { key: 'Enter' })
    expect(wrapper.emitted('keydown')).toBeUndefined()
    expect(field.element.value).toBe(text)
    expect(warn).toHaveBeenCalledTimes(2)
  } finally {
    wrapper.unmount()
    warn.mockRestore()
  }
})
