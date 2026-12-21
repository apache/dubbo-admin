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
import { describe, expect, it, vi, afterEach } from 'vitest'
import MarkdownIt from 'markdown-it'
import AnswerChecklist from '../AnswerChecklist.vue'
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

describe('MessageList interaction', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('keeps the reading position across stream blocks and follows a new turn or session', async () => {
    const messages = [user('1', 'question'), assistant('2', 'first block')]
    const wrapper = mountList(messages)
    const container = wrapper.get('.chat-scroll')
    Object.defineProperties(container.element, {
      scrollHeight: { value: 800 },
      clientHeight: { value: 300 }
    })
    await wrapper.setProps({ isAiThinking: true, isLoading: true })
    container.element.scrollTop = 50
    await container.trigger('scroll')
    await wrapper.setProps({ messages: [...messages] })
    await wrapper.setProps({ messages: [messages[0], assistant('2', 'both blocks')] })
    await wrapper.setProps({ isAiThinking: false, isLoading: false })
    expect(container.element.scrollTop).toBe(50)

    const history = [user('3', 'previous question'), assistant('4', 'previous reply')]
    await wrapper.setProps({ messages: history })
    expect(container.element.scrollTop).toBe(800)
    container.element.scrollTop = 50
    await container.trigger('scroll')
    await wrapper.setProps({ messages: [...history, user('5', 'next question')] })
    expect(container.element.scrollTop).toBe(800)
    wrapper.unmount()
  })

  it('keeps links and selectable code outside checkbox labels and bounds progress on updates', async () => {
    const items = ['<a href="#docs">Docs</a>', '<code>timeout</code>']
    const wrapper = mount(AnswerChecklist, { props: { items, labels: DEFAULT_AI_CHAT_LABELS } })
    expect(wrapper.get('a').element.closest('label')).toBeNull()
    await wrapper.get('code').trigger('click')
    expect(wrapper.get('.counter').text()).toBe('0 / 2')
    for (const box of wrapper.findAll('input')) await box.setValue(true)
    await wrapper.setProps({ items: [...items] })
    expect(wrapper.get('.counter').text()).toBe('2 / 2')
    await wrapper.setProps({ items: ['different'] })
    expect(wrapper.get('.counter').text()).toBe('0 / 1')
    await wrapper.setProps({ items: [] })
    expect(wrapper.get('.counter').text()).toBe('0 / 0')
    expect(wrapper.get<HTMLElement>('.meter i').element.style.width).toBe('0%')
    wrapper.unmount()
  })

  it('copies plain text without the Clipboard API and restores focus', async () => {
    vi.stubGlobal('navigator', {})
    const original = Object.getOwnPropertyDescriptor(document, 'execCommand')
    const copy = vi.fn(() => {
      const field = document.querySelector('textarea')
      expect(field?.readOnly).toBe(true)
      expect(field?.value).toBe('**original**')
      return true
    })
    Object.defineProperty(document, 'execCommand', { configurable: true, value: copy })
    const wrapper = mountList([assistant('2', '**original**')])
    document.body.appendChild(wrapper.element)
    try {
      const button = wrapper.get<HTMLButtonElement>('.byline button')
      button.element.focus()
      await button.trigger('click')
      expect(copy).toHaveBeenCalledWith('copy')
      expect(document.activeElement).toBe(button.element)
      expect(document.querySelector('textarea')).toBeNull()
      expect(button.text()).toContain(DEFAULT_AI_CHAT_LABELS.copied)
    } finally {
      wrapper.element.remove()
      wrapper.unmount()
      if (original) Object.defineProperty(document, 'execCommand', original)
      else Reflect.deleteProperty(document, 'execCommand')
    }
  })

  it('lets the user insert and edit a suggested question using a native button', async () => {
    const wrapper = mountList([])
    const content = 'Which instance timed out?'
    await wrapper.setProps({
      suggestions: [{ title: 'Timeouts', content, icon: '?', iconColor: 'teal' }]
    })
    await wrapper.get('button.question').trigger('click')
    expect(wrapper.emitted('suggestionClick')).toEqual([[content]])
  })

  it('renders a JSON code card even when the example contains event field names', () => {
    const source = '{"summary":"sample","usage":12}'
    const wrapper = mountList([assistant('2', '~~~json\n' + source + '\n~~~')])
    expect(wrapper.get('.snippet pre').text()).toBe(source)
    wrapper.unmount()
  })

  it('tracks completed steps locally, preserving formatting and the original answer', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    vi.stubGlobal('navigator', { clipboard: { writeText } })
    const content = 'Start here\n\n1. **Check** the logs\n2. Compare <i>latency</i>\n\nEnd.'
    const wrapper = mountList([assistant('2', content)])
    await wrapper.setProps({ isAiThinking: true })
    expect(wrapper.find('.checklist').exists()).toBe(false)
    await wrapper.setProps({ isAiThinking: false })
    expect(wrapper.findAll('.checklist input')).toHaveLength(2)
    expect(wrapper.get('.checklist .step-text strong').text()).toBe('Check')
    expect(wrapper.get('.checklist ol').text()).toContain('<i>latency</i>')
    await wrapper.get('.checklist input').setValue(true)
    expect(wrapper.get('.counter').text()).toBe('1 / 2')
    await wrapper.get('.checklist-toggle').trigger('click')
    expect(wrapper.get('.checklist ol').isVisible()).toBe(false)
    await wrapper.get('.checklist-toggle').trigger('click')
    expect(wrapper.get<HTMLInputElement>('.checklist input').element.checked).toBe(true)
    await wrapper.get('.checklist .reset').trigger('click')
    expect(wrapper.get('.counter').text()).toBe('0 / 2')
    await wrapper.get('.byline button').trigger('click')
    expect(writeText).toHaveBeenCalledWith(content)
    wrapper.unmount()
  })

  it('keeps nested lists and lists starting at another number as Markdown', () => {
    const wrapper = mountList([
      assistant('2', '3. Third\n4. Fourth\n\n---\n\n1. One\n   - sub-item\n2. Two')
    ])
    expect(wrapper.find('.checklist').exists()).toBe(false)
    expect(wrapper.get('ol').attributes('start')).toBe('3')
    expect(wrapper.get('ol ul').text()).toContain('sub-item')
  })

  it('copies only code, preserving whitespace and treating HTML as text', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    vi.stubGlobal('navigator', { clipboard: { writeText } })
    const code = '<item>\n  value\n</item>\n'
    const wrapper = mountList([assistant('2', 'Before\n\n~~~xml\n' + code + '~~~\n\nAfter')])
    expect(wrapper.get('.snippet-title').text()).toContain('xml')
    expect(wrapper.find('.snippet item').exists()).toBe(false)
    expect(wrapper.text()).toContain('Before')
    expect(wrapper.text()).toContain('After')
    await wrapper.get('.snippet button').trigger('click')
    expect(writeText).toHaveBeenCalledWith(code)
    wrapper.unmount()
  })

  it('copies each nested code block without flattening the list or quote', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    vi.stubGlobal('navigator', { clipboard: { writeText } })
    const source = [
      '3. **Configure**',
      '',
      '   ~~~yaml',
      '   provider:',
      '     timeout: 2000',
      '   ~~~',
      '',
      '   > ~~~xml',
      '   > <retry count="1" />',
      '   > ~~~',
      '',
      '4. Verify',
      '',
      '       echo done',
      '',
      'After'
    ].join('\n')
    const wrapper = mountList([assistant('2', source)])
    expect(wrapper.get('ol').attributes('start')).toBe('3')
    expect(wrapper.findAll('ol > li')).toHaveLength(2)
    expect(wrapper.get('li strong').text()).toBe('Configure')
    expect(wrapper.find('blockquote retry').exists()).toBe(false)
    expect(wrapper.get('li blockquote .snippet pre').text()).toBe('<retry count="1" />')
    const buttons = wrapper.findAll('li .snippet button')
    expect(buttons).toHaveLength(3)
    for (const button of buttons) await button.trigger('click')
    await wrapper.get('.byline button').trigger('click')
    expect(writeText.mock.calls).toEqual([
      ['provider:\n  timeout: 2000\n'],
      ['<retry count="1" />\n'],
      ['echo done\n'],
      [source]
    ])
    expect(wrapper.text()).toContain('After')
    wrapper.unmount()
  })

  it('offers shortcuts only for the latest complete answer', async () => {
    const wrapper = mountList([assistant('1', 'answer')])
    await wrapper.setProps({
      followUps: [{ title: 'Verify', content: 'How?', icon: '?' }],
      isAiThinking: true
    })
    expect(wrapper.find('.follow-ups').exists()).toBe(false)
    await wrapper.setProps({ isAiThinking: false })
    expect(wrapper.find('.follow-ups').exists()).toBe(true)
    await wrapper.setProps({
      messages: [assistant('1', 'answer'), assistant('2', 'offline', 'error')]
    })
    expect(wrapper.find('.follow-ups').exists()).toBe(false)
  })

  it('copies the original Markdown only after the response finishes', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    vi.stubGlobal('navigator', { clipboard: { writeText } })
    const answer = '1. **Check** the provider'
    const wrapper = mountList([user('1', 'question'), assistant('2', answer)])
    await wrapper.setProps({ isAiThinking: true })
    expect(wrapper.find('.byline button').exists()).toBe(false)
    expect(wrapper.find('.progress').exists()).toBe(true)
    await wrapper.setProps({ isAiThinking: false })
    expect(wrapper.get('.markdown-body ol strong').text()).toBe('Check')
    await wrapper.get('.byline button').trigger('click')
    expect(writeText).toHaveBeenCalledWith(answer)
    wrapper.unmount()
  })
})
