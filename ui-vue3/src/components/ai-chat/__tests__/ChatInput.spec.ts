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
  it('keeps conversation actions out of the composer', async () => {
    const wrapper = mount(ChatInput, {
      props: { isLoading: false, labels: DEFAULT_AI_CHAT_LABELS },
      slots: { default: '<span class="context">Context</span>' }
    })
    await wrapper.get('textarea').setValue('hello')
    expect(wrapper.findAll('button')).toHaveLength(1)
    expect(wrapper.get('button.send').text()).toBe(DEFAULT_AI_CHAT_LABELS.send)
    expect(wrapper.get('.composer-tools .context').text()).toBe('Context')
    await wrapper.get('button.send').trigger('click')
    expect(wrapper.emitted('sendMessage')).toHaveLength(1)
    wrapper.unmount()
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
