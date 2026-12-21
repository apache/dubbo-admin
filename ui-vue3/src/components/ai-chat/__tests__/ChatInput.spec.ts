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

describe('ChatInput controls', () => {
  it('only shows the send button when the drawer provides the conversation controls', async () => {
    const wrapper = mount(ChatInput, {
      props: { isLoading: false, labels: DEFAULT_AI_CHAT_LABELS }
    })
    try {
      expect(wrapper.findAll('button')).toHaveLength(1)
      expect(wrapper.get('button').text()).toBe(DEFAULT_AI_CHAT_LABELS.send)
      await wrapper.setProps({ messages: [], showHistory: true })
      const history = wrapper
        .findAll('button')
        .find((button) => button.text() === DEFAULT_AI_CHAT_LABELS.history)
      expect(wrapper.get('[data-testid="clear-chat"]').attributes('aria-haspopup')).toBeUndefined()
      expect(history).toBeDefined()
      await history!.trigger('click')
      expect(wrapper.emitted('handleViewHistory')).toHaveLength(1)
    } finally {
      wrapper.unmount()
    }
  })

  it('disables send for an empty or busy composer and allows Shift + Enter', async () => {
    const wrapper = mount(ChatInput, {
      props: { isLoading: false, labels: DEFAULT_AI_CHAT_LABELS }
    })
    const field = wrapper.get('textarea')
    expect(wrapper.get<HTMLButtonElement>('button.send').element.disabled).toBe(true)
    await field.setValue('检查实例')
    expect(wrapper.get<HTMLButtonElement>('button.send').element.disabled).toBe(false)
    await field.trigger('keydown', { key: 'Enter', shiftKey: true })
    expect(wrapper.emitted('sendMessage')).toBeUndefined()
    expect(wrapper.emitted('keydown')?.[0][0]).toMatchObject({ key: 'Enter', shiftKey: true })
    await wrapper.setProps({ isLoading: true })
    expect(wrapper.get<HTMLButtonElement>('button.send').element.disabled).toBe(true)
  })
})

describe('ChatInput request budget', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('preserves oversized input and blocks both click and Enter submission', async () => {
    const warning = vi.spyOn(message, 'warning').mockImplementation(() => undefined as never)
    const wrapper = mount(ChatInput, {
      props: { isLoading: false, labels: DEFAULT_AI_CHAT_LABELS, maxRequestBytes: 8 }
    })
    const textarea = wrapper.find('textarea')
    await textarea.setValue('123456789')
    await wrapper.get('button.send').trigger('click')
    await textarea.trigger('keydown', { key: 'Enter', shiftKey: false })
    await flushPromises()

    expect(wrapper.emitted('sendMessage')).toBeUndefined()
    expect(wrapper.emitted('keydown')).toBeUndefined()
    expect(textarea.element.value).toBe('123456789')
    expect(warning).toHaveBeenCalled()
    expect(warning).toHaveBeenCalledWith(DEFAULT_AI_CHAT_LABELS.messageTooLarge)
  })
})
