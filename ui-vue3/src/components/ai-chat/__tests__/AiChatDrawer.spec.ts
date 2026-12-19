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

import { defineComponent, h, reactive, ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { message } from 'ant-design-vue'
import AiChatDrawer from '../AiChatDrawer.vue'
import { AIAPIError } from '@/api/service/aiMemory'
import { chatErrorKey } from '../errors'
import type { ChatService, ChatSuggestion } from '../types'

const DrawerStub = defineComponent({
  name: 'DrawerStub',
  props: {
    open: Boolean,
    title: String
  },
  emits: ['update:open'],
  setup(_, { emit, slots }) {
    return () =>
      h('section', [
        h('button', { class: 'close-drawer', onClick: () => emit('update:open', false) }),
        slots.default?.()
      ])
  }
})

const MessageListStub = defineComponent({
  name: 'MessageList',
  props: ['messages', 'labels', 'suggestions'],
  emits: ['retryLastMessage'],
  setup(_, { emit, expose }) {
    expose({ scrollToBottom: vi.fn() })
    return () => h('button', { class: 'retry-message', onClick: () => emit('retryLastMessage') })
  }
})

const ChatInputStub = defineComponent({
  name: 'ChatInput',
  props: ['labels'],
  emits: ['sendMessage'],
  setup(_, { emit, expose }) {
    const inputMessage = ref('')
    expose({ inputMessage, focus: vi.fn() })
    return () => h('button', { class: 'send-message', onClick: () => emit('sendMessage') })
  }
})

const SessionHistoryModalStub = defineComponent({
  name: 'SessionHistoryModal',
  props: ['visible', 'sessions', 'labels'],
  setup() {
    return () => h('div')
  }
})

const createEmptyStream = () =>
  new ReadableStream<Uint8Array>({
    start(controller) {
      controller.close()
    }
  })

const createMessageStream = (content: string, final?: Record<string, unknown>) => {
  const encoder = new TextEncoder()
  const finalEvent = final ? `event: message_delta\ndata: ${JSON.stringify({ final })}\n\n` : ''
  return new ReadableStream<Uint8Array>({
    start(controller) {
      controller.enqueue(
        encoder.encode(
          `event: message_start\ndata: {}\n\nevent: content_block_delta\ndata: ${JSON.stringify({
            index: 0,
            delta: { type: 'text_delta', text: content }
          })}\n\n${finalEvent}event: message_stop\ndata: {}\n\n`
        )
      )
      controller.close()
    }
  })
}

const mountDrawer = (service: ChatService<unknown>, extraProps = {}) =>
  mount(AiChatDrawer, {
    props: {
      open: true,
      service,
      ...extraProps
    },
    global: {
      stubs: {
        'a-drawer': DrawerStub,
        MessageList: MessageListStub,
        ChatInput: ChatInputStub,
        SessionHistoryModal: SessionHistoryModalStub
      }
    }
  })

const mountDrawerWithMessages = (service: ChatService<unknown>) => {
  Object.defineProperty(HTMLElement.prototype, 'scrollTo', {
    configurable: true,
    value: vi.fn()
  })
  return mount(AiChatDrawer, {
    props: { open: true, service },
    global: {
      stubs: {
        'a-drawer': DrawerStub,
        'a-button': true,
        ChatInput: ChatInputStub
      }
    }
  })
}

describe('AiChatDrawer', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('maps chat transport errors independently from memory errors', () => {
    expect(chatErrorKey(new AIAPIError('SESSION_BUSY', 409))).toBe('aiChat.errors.SESSION_BUSY')
    expect(chatErrorKey(new AIAPIError('INTERACTION_IN_PROGRESS', 409))).toBe(
      'aiChat.errors.INTERACTION_IN_PROGRESS'
    )
    expect(chatErrorKey(new AIAPIError('IDEMPOTENCY_CONFLICT', 409))).toBe(
      'aiChat.errors.IDEMPOTENCY_CONFLICT'
    )
    expect(chatErrorKey(new AIAPIError('RESOURCE_EXHAUSTED', 429))).toBe(
      'aiChat.errors.RESOURCE_EXHAUSTED'
    )
    expect(chatErrorKey(new AIAPIError('UNKNOWN', 500))).toBe('aiChat.errors.SERVER_ERROR')
    expect(chatErrorKey(new Error('offline'))).toBeUndefined()
  })

  it('sends messages through the injected service with collected context', async () => {
    const context = { page: 'instances', resourceId: 'demo' }
    const service: ChatService<unknown> = {
      createSession: vi.fn().mockResolvedValue('session-1'),
      sendChatMessage: vi.fn().mockResolvedValue(createEmptyStream())
    }
    const collectContext = vi.fn(() => context)
    const wrapper = mountDrawer(service, { collectContext })
    const input = wrapper.findComponent(ChatInputStub)
    const exposed = input.vm.$.exposed as { inputMessage: { value: string } }

    exposed.inputMessage.value = 'inspect this resource'
    await input.find('.send-message').trigger('click')
    await flushPromises()

    expect(service.createSession).toHaveBeenCalledOnce()
    expect(collectContext).toHaveBeenCalledOnce()
    expect(service.sendChatMessage).toHaveBeenCalledWith(
      'inspect this resource',
      'session-1',
      context,
      expect.stringMatching(/^[0-9a-f-]{36}$/)
    )
  })

  it('sends when crypto.randomUUID is unavailable', async () => {
    // Non-secure contexts (plain HTTP on a non-localhost address) expose
    // neither randomUUID nor getRandomValues.
    vi.stubGlobal('crypto', {})
    const service: ChatService<unknown> = {
      createSession: vi.fn().mockResolvedValue('session-1'),
      sendChatMessage: vi.fn().mockResolvedValue(createEmptyStream())
    }
    const wrapper = mountDrawer(service, { collectContext: () => ({ page: 'instances' }) })
    const input = wrapper.findComponent(ChatInputStub)
    const exposed = input.vm.$.exposed as { inputMessage: { value: string } }

    exposed.inputMessage.value = 'inspect this resource'
    await input.find('.send-message').trigger('click')
    await flushPromises()

    expect(service.sendChatMessage).toHaveBeenCalledOnce()
    const key = vi.mocked(service.sendChatMessage).mock.calls[0][3]
    expect(typeof key).toBe('string')
    expect(key.length).toBeGreaterThan(0)
  })

  it('builds a UUID from getRandomValues when randomUUID is absent', async () => {
    const getRandomValues = vi.fn((bytes: Uint8Array) => {
      bytes.fill(7)
      return bytes
    })
    vi.stubGlobal('crypto', { getRandomValues })
    const service: ChatService<unknown> = {
      createSession: vi.fn().mockResolvedValue('session-1'),
      sendChatMessage: vi.fn().mockResolvedValue(createEmptyStream())
    }
    const wrapper = mountDrawer(service, { collectContext: () => ({ page: 'instances' }) })
    const input = wrapper.findComponent(ChatInputStub)
    const exposed = input.vm.$.exposed as { inputMessage: { value: string } }

    exposed.inputMessage.value = 'inspect this resource'
    await input.find('.send-message').trigger('click')
    await flushPromises()

    expect(getRandomValues).toHaveBeenCalledOnce()
    const key = vi.mocked(service.sendChatMessage).mock.calls[0][3]
    expect(key).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/)
  })

  it('reuses the logical request key and context snapshot when retrying', async () => {
    const firstContext = reactive({ page: 'instances', selection: { version: 1 } })
    const collectContext = vi.fn(() => firstContext)
    const service: ChatService<unknown> = {
      createSession: vi.fn().mockResolvedValue('session-1'),
      sendChatMessage: vi
        .fn()
        .mockRejectedValueOnce(new Error('network failed'))
        .mockResolvedValueOnce(createEmptyStream())
    }
    const wrapper = mountDrawer(service, { collectContext })
    const input = wrapper.findComponent(ChatInputStub)
    const exposed = input.vm.$.exposed as { inputMessage: { value: string } }
    exposed.inputMessage.value = 'inspect this resource'

    await input.find('.send-message').trigger('click')
    await flushPromises()
    expect(wrapper.emitted('request-accepted')).toBeUndefined()
    const originalUserMessage = wrapper.findComponent(MessageListStub).props('messages')[0]
    firstContext.page = 'services'
    firstContext.selection.version = 2
    await wrapper.find('.retry-message').trigger('click')
    await flushPromises()

    expect(service.sendChatMessage).toHaveBeenCalledTimes(2)
    const firstCall = vi.mocked(service.sendChatMessage).mock.calls[0]
    const retryCall = vi.mocked(service.sendChatMessage).mock.calls[1]
    expect(retryCall[0]).toBe(firstCall[0])
    expect(retryCall[1]).toBe(firstCall[1])
    expect(firstCall[2]).toEqual({ page: 'instances', selection: { version: 1 } })
    expect(retryCall[2]).toEqual({ page: 'instances', selection: { version: 1 } })
    expect(retryCall[3]).toBe(firstCall[3])
    expect(collectContext).toHaveBeenCalledOnce()
    expect(wrapper.emitted('request-accepted')).toEqual([
      [{ page: 'instances', selection: { version: 1 } }]
    ])
    const renderedMessages = wrapper.findComponent(MessageListStub).props('messages') as Array<{
      role: string
    }>
    expect(renderedMessages).toHaveLength(2)
    expect(renderedMessages[0]).toBe(originalUserMessage)
    expect(renderedMessages.map((item) => item.role)).toEqual(['user', 'assistant'])
  })

  it('cycles through suggestions, preserves edited drafts and never auto-sends follow-ups', async () => {
    const suggestions = Array.from({ length: 8 }, (_, i) => ({
      title: 'Topic ' + i,
      icon: '?',
      content: 'Question ' + i
    }))
    const followUps = [{ title: 'Verify', icon: '?', content: 'How can I verify this?' }]
    const service = {
      createSession: vi.fn().mockResolvedValue('session-1'),
      sendChatMessage: vi.fn().mockResolvedValue(createMessageStream('Check the provider.'))
    }
    const wrapper = mount(AiChatDrawer, {
      props: { open: true, service, suggestions, followUps },
      global: { stubs: { 'a-drawer': DrawerStub, 'a-button': true } }
    })
    const field = wrapper.get('textarea')
    const newChat = wrapper.get('[data-testid="new-chat"]')
    expect(newChat.attributes('disabled')).toBeDefined()
    expect(wrapper.findAll('.question')).toHaveLength(4)
    await wrapper.get('.question').trigger('click')
    expect(field.element.value).toBe('Question 0')
    await wrapper.get('.next-questions').trigger('click')
    await wrapper.get('.question').trigger('click')
    expect(field.element.value).toBe('Question 4')
    await wrapper.get('.next-questions').trigger('click')
    expect(wrapper.get('.question').text()).toContain('Topic 0')
    expect(service.createSession).not.toHaveBeenCalled()
    await wrapper.get('.send').trigger('click')
    await flushPromises()
    expect(newChat.attributes('disabled')).toBeUndefined()
    await field.setValue('I checked the logs')
    const follow = wrapper.get('.follow-ups button')
    await follow.trigger('click')
    await follow.trigger('click')
    expect(field.element.value).toBe('I checked the logs\nHow can I verify this?')
    await field.setValue('Notes  \n\n')
    await follow.trigger('click')
    expect(field.element.value).toBe('Notes\nHow can I verify this?')
    await field.setValue('Notes\nHow can I verify this?\nMore notes')
    await follow.trigger('click')
    expect(field.element.value).toBe('Notes\nHow can I verify this?\nMore notes')
    expect(service.sendChatMessage).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('keeps usage open during selection and closes on outside pointer, focus or Escape', async () => {
    const wrapper = mountDrawer({
      createSession: vi.fn().mockResolvedValue('session-1'),
      sendChatMessage: vi
        .fn()
        .mockResolvedValue(createMessageStream('Answer', { usage: { totalTokens: 29 } }))
    })
    const exposed = wrapper.findComponent(ChatInputStub).vm.$.exposed as {
      inputMessage: { value: string }
    }
    exposed.inputMessage.value = 'question'
    await wrapper.get('.send-message').trigger('click')
    await flushPromises()
    const panel = wrapper.get('details')
    panel.element.open = true
    await panel.trigger('toggle')
    await panel.get('summary').trigger('focusout', { relatedTarget: panel.get('b').element })
    await panel.get('.usage-panel').trigger('pointerdown')
    await panel.get('summary').trigger('focusout', { relatedTarget: null })
    expect(panel.element.open).toBe(true)
    document.body.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    expect(panel.element.open).toBe(false)
    panel.element.open = true
    await panel.trigger('toggle')
    document.body.dispatchEvent(new Event('focusin', { bubbles: true }))
    expect(panel.element.open).toBe(false)
    const escape = vi.fn()
    wrapper.element.addEventListener('keydown', escape)
    panel.element.open = true
    await panel.get('summary').trigger('keydown', { key: 'Escape' })
    expect(panel.element.open).toBe(false)
    expect(escape).not.toHaveBeenCalled()
    await panel.get('summary').trigger('keydown', { key: 'Escape' })
    expect(escape).toHaveBeenCalledOnce()
    wrapper.unmount()
  })

  it('works without session history and forwards labels and suggestions', () => {
    const service: ChatService<unknown> = {
      createSession: vi.fn().mockResolvedValue('session-1'),
      sendChatMessage: vi.fn().mockResolvedValue(createEmptyStream())
    }
    const suggestions: ChatSuggestion[] = [
      { icon: '?', iconColor: 'text-blue-500', title: 'Inspect', content: 'Inspect this page' }
    ]
    const wrapper = mountDrawer(service, {
      labels: { title: 'Project Assistant' },
      suggestions
    })

    expect(wrapper.find('[data-testid="chat-history"]').exists()).toBe(false)
    expect(wrapper.findComponent(SessionHistoryModalStub).exists()).toBe(false)
    expect(wrapper.findComponent(MessageListStub).props('labels').title).toBe('Project Assistant')
    expect(wrapper.findComponent(MessageListStub).props('suggestions')).toEqual(suggestions)
  })

  it('enables history only when the complete history service is available', () => {
    const service: ChatService<unknown> = {
      createSession: vi.fn().mockResolvedValue('session-1'),
      sendChatMessage: vi.fn().mockResolvedValue(createEmptyStream()),
      getSessions: vi.fn().mockResolvedValue([]),
      getSessionInfo: vi.fn(),
      deleteSession: vi.fn()
    }
    const wrapper = mountDrawer(service)

    expect(wrapper.find('[data-testid="chat-history"]').exists()).toBe(true)
    expect(wrapper.findComponent(SessionHistoryModalStub).exists()).toBe(true)
  })

  it('emits an open state update when the drawer closes', async () => {
    const service: ChatService<unknown> = {
      createSession: vi.fn().mockResolvedValue('session-1'),
      sendChatMessage: vi.fn().mockResolvedValue(createEmptyStream())
    }
    const wrapper = mountDrawer(service)

    await wrapper.find('.close-drawer').trigger('click')

    expect(wrapper.emitted('update:open')).toContainEqual([false])
  })

  it('escapes raw HTML in user and model messages', async () => {
    vi.spyOn(console, 'log').mockImplementation(() => undefined)
    const rawHTML = '<img src="x" onerror="alert(1)">'
    const service: ChatService<unknown> = {
      createSession: vi.fn().mockResolvedValue('session-1'),
      sendChatMessage: vi.fn().mockResolvedValue(createMessageStream(rawHTML))
    }
    const wrapper = mountDrawerWithMessages(service)
    const input = wrapper.findComponent(ChatInputStub)
    const exposed = input.vm.$.exposed as { inputMessage: { value: string } }

    exposed.inputMessage.value = rawHTML
    await input.find('.send-message').trigger('click')
    await flushPromises()

    expect(wrapper.find('img[onerror]').exists()).toBe(false)
    expect(wrapper.text()).toContain(rawHTML)
  })

  it('escapes raw HTML in error messages', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => undefined)
    const rawHTML = '<img src="x" onerror="alert(1)">'
    const service: ChatService<unknown> = {
      createSession: vi.fn().mockResolvedValue('session-1'),
      sendChatMessage: vi.fn().mockRejectedValue(new Error(rawHTML))
    }
    const wrapper = mountDrawerWithMessages(service)
    const input = wrapper.findComponent(ChatInputStub)
    const exposed = input.vm.$.exposed as { inputMessage: { value: string } }

    exposed.inputMessage.value = 'trigger an error'
    await input.find('.send-message').trigger('click')
    await flushPromises()

    expect(wrapper.find('img[onerror]').exists()).toBe(false)
    expect(wrapper.text()).toContain(rawHTML)
  })

  it('keeps the composer draft when retrying', async () => {
    const service: ChatService<unknown> = {
      createSession: vi.fn().mockResolvedValue('session-1'),
      sendChatMessage: vi
        .fn()
        .mockRejectedValueOnce(new Error('network failed'))
        .mockResolvedValueOnce(createEmptyStream())
    }
    const wrapper = mountDrawer(service)
    const input = wrapper.findComponent(ChatInputStub)
    const exposed = input.vm.$.exposed as { inputMessage: { value: string } }

    exposed.inputMessage.value = 'first message'
    await input.find('.send-message').trigger('click')
    await flushPromises()

    exposed.inputMessage.value = 'draft in progress'
    await wrapper.find('.retry-message').trigger('click')
    await flushPromises()

    expect(exposed.inputMessage.value).toBe('draft in progress')
    expect(service.sendChatMessage).toHaveBeenCalledTimes(2)
    expect(vi.mocked(service.sendChatMessage).mock.calls[1][0]).toBe('first message')
  })

  it('keeps the composer draft when the server rejects an oversized request', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => undefined)
    const service: ChatService<unknown> = {
      createSession: vi.fn().mockResolvedValue('session-1'),
      sendChatMessage: vi.fn().mockRejectedValue(new AIAPIError('MESSAGE_TOO_LARGE', 413))
    }
    const wrapper = mountDrawer(service)
    const input = wrapper.findComponent(ChatInputStub)
    const exposed = input.vm.$.exposed as { inputMessage: { value: string } }

    exposed.inputMessage.value = 'near-limit message'
    await input.find('.send-message').trigger('click')
    await flushPromises()

    expect(exposed.inputMessage.value).toBe('near-limit message')
    expect(service.sendChatMessage).toHaveBeenCalledOnce()
  })

  it('drops the trailing error bubble when retrying a failed session creation', async () => {
    const service: ChatService<unknown> = {
      createSession: vi
        .fn()
        .mockRejectedValueOnce(new Error('session failed'))
        .mockResolvedValue('session-1'),
      sendChatMessage: vi.fn().mockResolvedValue(createEmptyStream())
    }
    const wrapper = mountDrawer(service)
    const input = wrapper.findComponent(ChatInputStub)
    const exposed = input.vm.$.exposed as { inputMessage: { value: string } }

    exposed.inputMessage.value = 'hello'
    await input.find('.send-message').trigger('click')
    await flushPromises()

    const afterFailure = wrapper.findComponent(MessageListStub).props('messages') as Array<{
      role: string
      type?: string
    }>
    expect(afterFailure.map((item) => item.type)).toEqual(['error'])

    await wrapper.find('.retry-message').trigger('click')
    await flushPromises()

    const afterRetry = wrapper.findComponent(MessageListStub).props('messages') as Array<{
      role: string
      type?: string
    }>
    expect(afterRetry.map((item) => item.role)).toEqual(['user', 'assistant'])
    expect(afterRetry.some((item) => item.type === 'error')).toBe(false)
  })

  it('does not retry the previous request after a context snapshot failure', async () => {
    let collectCalls = 0
    const collectContext = vi.fn(() => {
      collectCalls += 1
      if (collectCalls === 2) throw new Error('cannot snapshot')
      return { page: 'instances' }
    })
    const service: ChatService<unknown> = {
      createSession: vi.fn().mockResolvedValue('session-1'),
      sendChatMessage: vi.fn().mockResolvedValue(createEmptyStream())
    }
    const wrapper = mountDrawer(service, { collectContext })
    const input = wrapper.findComponent(ChatInputStub)
    const exposed = input.vm.$.exposed as { inputMessage: { value: string } }

    exposed.inputMessage.value = 'first message'
    await input.find('.send-message').trigger('click')
    await flushPromises()
    expect(service.sendChatMessage).toHaveBeenCalledTimes(1)

    exposed.inputMessage.value = 'second message'
    await input.find('.send-message').trigger('click')
    await flushPromises()

    await wrapper.find('.retry-message').trigger('click')
    await flushPromises()

    // Retrying must not replay the first message's key into this failure.
    expect(service.sendChatMessage).toHaveBeenCalledTimes(1)
  })

  it('clears retry state when starting a new chat', async () => {
    const service: ChatService<unknown> = {
      createSession: vi.fn().mockResolvedValue('session-1'),
      sendChatMessage: vi
        .fn()
        .mockRejectedValueOnce(new Error('network failed'))
        .mockResolvedValue(createEmptyStream())
    }
    const wrapper = mountDrawer(service)
    const input = wrapper.findComponent(ChatInputStub)
    const exposed = input.vm.$.exposed as { inputMessage: { value: string } }

    exposed.inputMessage.value = 'old conversation message'
    await input.find('.send-message').trigger('click')
    await flushPromises()
    expect(service.sendChatMessage).toHaveBeenCalledTimes(1)

    await wrapper.get('.new-chat').trigger('click')
    await flushPromises()
    await wrapper.find('.retry-message').trigger('click')
    await flushPromises()

    // The stale key/message must not be replayed into the new Session.
    expect(service.sendChatMessage).toHaveBeenCalledTimes(1)
  })

  it('keeps an empty chat local and can retry a failed first send', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => undefined)
    const service: ChatService<unknown> = {
      createSession: vi
        .fn()
        .mockRejectedValueOnce(new Error('session failed'))
        .mockResolvedValue('session-2'),
      sendChatMessage: vi.fn().mockResolvedValue(createEmptyStream())
    }
    const wrapper = mountDrawer(service)
    await wrapper.get('.new-chat').trigger('click')
    await flushPromises()
    await wrapper.get('.new-chat').trigger('click')
    await flushPromises()

    expect(service.createSession).not.toHaveBeenCalled()
    const composer = wrapper.findComponent(ChatInputStub).vm.$.exposed as {
      inputMessage: { value: string }
    }
    composer.inputMessage.value = 'first send'
    await wrapper.get('.send-message').trigger('click')
    await flushPromises()
    expect(composer.inputMessage.value).toBe('first send')
    await wrapper.get('.retry-message').trigger('click')
    await flushPromises()
    expect(service.createSession).toHaveBeenCalledTimes(2)
    expect(service.sendChatMessage).toHaveBeenCalledOnce()
  })

  it('shows a persistence warning without hiding the generated answer', async () => {
    const warning = vi.spyOn(message, 'warning').mockImplementation(() => undefined as never)
    const service: ChatService<unknown> = {
      createSession: vi.fn().mockResolvedValue('session-1'),
      sendChatMessage: vi.fn().mockResolvedValue(
        createMessageStream('answer remains visible', {
          degraded: true,
          degradation_reason: 'PERSISTENCE_UNAVAILABLE'
        })
      )
    }
    const wrapper = mountDrawer(service)
    const input = wrapper.findComponent(ChatInputStub)
    const exposed = input.vm.$.exposed as { inputMessage: { value: string } }
    exposed.inputMessage.value = 'question'
    await input.find('.send-message').trigger('click')
    await flushPromises()

    expect(warning).toHaveBeenCalledWith(expect.stringContaining('storage error'))
    expect(service.sendChatMessage).toHaveBeenCalledTimes(1)
  })
})
