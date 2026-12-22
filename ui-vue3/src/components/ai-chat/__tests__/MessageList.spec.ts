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

import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import MarkdownIt from 'markdown-it'
import MessageList from '../MessageList.vue'
import { DEFAULT_AI_CHAT_LABELS, type ChatMessage } from '../types'

const md = new MarkdownIt({ html: false })

const user = (id: string, content: string): ChatMessage => ({
  id,
  content,
  role: 'user',
  timestamp: Number(id)
})

const assistant = (id: string, content: string, type?: ChatMessage['type']): ChatMessage => ({
  id,
  content,
  role: 'assistant',
  timestamp: Number(id),
  type
})

const mountList = (messages: ChatMessage[], lastUserMessage = '') =>
  mount(MessageList, {
    props: {
      messages,
      isAiThinking: false,
      isLoading: false,
      lastUserMessage,
      md,
      labels: DEFAULT_AI_CHAT_LABELS,
      suggestions: []
    },
    global: {
      stubs: {
        'a-button': { template: '<button class="retry-stub"><slot /></button>' }
      }
    }
  })

it('does not move a reader on a partial answer, failure or completion, and follows the next turn', async () => {
  const question = user('1', 'question')
  const wrapper = mountList([question, assistant('2', 'begin')])
  const container = wrapper.element as HTMLElement
  Object.defineProperties(container, {
    scrollHeight: { value: 800 },
    clientHeight: { value: 300 },
    scrollTo: {
      value: ({ top }: { top: number }) => {
        container.scrollTop = top
      }
    }
  })
  await wrapper.setProps({ isLoading: true, isAiThinking: true })
  container.scrollTop = 50
  await wrapper.trigger('scroll')
  await wrapper.setProps({ messages: [question, assistant('2', 'begin and more')] })
  await wrapper.setProps({
    messages: [question, assistant('2', 'interrupted', 'error')],
    isLoading: false,
    isAiThinking: false
  })
  expect(container.scrollTop).toBe(50)
  await wrapper.setProps({ messages: [question, assistant('2', 'complete')] })
  expect(container.scrollTop).toBe(50)
  await wrapper.setProps({ messages: [question, assistant('2', 'complete'), user('3', 'next')] })
  expect(container.scrollTop).toBe(800)
  wrapper.unmount()
})

it.each([0, 3])(
  'preserves a list starting at %i during streaming, completion and history',
  async (start) => {
    const text = start + '. Restart\n' + (start + 1) + '. Observe\n\nRepeat step ' + (start + 1)
    const wrapper = mountList([assistant('1', text)])
    const check = () => {
      expect(wrapper.get('ol').attributes('start')).toBe(String(start))
      expect(wrapper.findAll('li').map((item) => item.text())).toEqual(['Restart', 'Observe'])
      expect(wrapper.find('input[type="checkbox"]').exists()).toBe(false)
    }
    check()
    await wrapper.setProps({ isAiThinking: true })
    check()
    await wrapper.setProps({ isAiThinking: false })
    check()
    wrapper.unmount()
  }
)

describe('MessageList retry affordance', () => {
  it('does not offer retry on a historical error', () => {
    const wrapper = mountList(
      [
        user('1', 'first question'),
        assistant('2', 'first failure', 'error'),
        user('3', 'second question'),
        assistant('4', 'second answer')
      ],
      'second question'
    )

    expect(wrapper.find('.retry-stub').exists()).toBe(false)
  })

  it('offers retry on the trailing error while retry state is available', () => {
    const wrapper = mountList(
      [user('1', 'question'), assistant('2', 'failure', 'error')],
      'question'
    )

    expect(wrapper.find('.retry-stub').exists()).toBe(true)
  })

  it('hides retry when the conversation no longer has retry state', () => {
    const wrapper = mountList([user('1', 'question'), assistant('2', 'failure', 'error')], '')

    expect(wrapper.find('.retry-stub').exists()).toBe(false)
  })
})
