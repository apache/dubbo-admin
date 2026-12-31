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
import MessageList from '../MessageList.vue'
import AiChatDrawer from '../AiChatDrawer.vue'
import { AIAPIError } from '@/api/service/aiMemory'
import { chatErrorKey } from '../errors'
import { DEFAULT_AI_CHAT_LABELS, type ChatService, type ChatSuggestion } from '../types'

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
  props: ['labels', 'showHistory'],
  emits: ['sendMessage', 'handleNewChat'],
  setup(_, { emit, expose }) {
    const inputMessage = ref('')
    expose({ inputMessage, focus: vi.fn() })
    return () =>
      h('div', [
        h('button', { class: 'send-message', onClick: () => emit('sendMessage') }),
        h('button', { class: 'new-chat', onClick: () => emit('handleNewChat') })
      ])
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
      controller.enqueue(new TextEncoder().encode('event: message_stop\ndata: {}\n\n'))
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

const mountConversation = (service: ChatService<unknown>) =>
  mount(AiChatDrawer, {
    props: { open: true, service },
    global: {
      stubs: {
        'a-drawer': DrawerStub,
        'a-modal': { props: ['open'], template: '<section v-if="open"><slot /></section>' },
        'a-button': { template: '<button><slot /></button>' },
        MessageList: MessageListStub,
        SessionHistoryModal: SessionHistoryModalStub
      }
    }
  })

const send = async (wrapper: ReturnType<typeof mountConversation>, text = 'question') => {
  const field = wrapper.get('textarea')
  await field.setValue(text)
  await field.trigger('keydown', { key: 'Enter' })
  await flushPromises()
}

const clickAction = async (wrapper: ReturnType<typeof mountConversation>, label: string) => {
  const button = wrapper.findAll('button').find((item) => item.text().trim() === label)
  expect(button?.isVisible()).toBe(true)
  await button!.trigger('click')
  await flushPromises()
}

const historyService = () => ({
  createSession: vi.fn().mockResolvedValueOnce('first').mockResolvedValue('next'),
  getSessions: vi.fn().mockResolvedValue([]),
  getSessionInfo: vi.fn(),
  deleteSession: vi.fn(),
  sendChatMessage: vi.fn().mockImplementation(async () => createMessageStream('answer'))
})

describe('AiChatDrawer', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('reads fragmented UTF-8, multiline SSE data and top-level usage without filtering JSON answers', async () => {
    const content = '{"summary":"超时","usage":"查调用方","heartbeat":0}'
    const payload =
      ': keep-alive\r\n\r\nevent:content_block_delta\r\ndata: {"index":0,\r\ndata: "delta":{"type":"text_delta","text":' +
      JSON.stringify(content) +
      '}}\r\n\r\n' +
      'event: message_delta\ndata: {"usage":{"inputTokens":17,"outputTokens":32,"totalTokens":49}}\n\n' +
      'event: message_stop\ndata: {}\n\n'
    const service = historyService()
    service.sendChatMessage.mockResolvedValue(
      new ReadableStream({
        start(controller) {
          for (const byte of new TextEncoder().encode(payload))
            controller.enqueue(Uint8Array.of(byte))
          controller.close()
        }
      })
    )
    const wrapper = mountConversation(service)
    await send(wrapper)
    expect(wrapper.findComponent(MessageListStub).props('messages')[1].content).toBe(content)
    for (const value of ['17', '32', '49']) expect(wrapper.text()).toContain(value)
  })

  it('rejects an array even when the server labels it as message_stop', async () => {
    const service = historyService()
    service.sendChatMessage.mockResolvedValueOnce(
      new ReadableStream({
        start(controller) {
          controller.enqueue(new TextEncoder().encode('event: message_stop\ndata: []\n\n'))
          controller.close()
        }
      })
    )
    const wrapper = mountConversation(service)
    await send(wrapper)
    expect(wrapper.findComponent(MessageListStub).props('messages')[1]).toMatchObject({
      type: 'error',
      content: DEFAULT_AI_CHAT_LABELS.parseStreamError
    })
    wrapper.unmount()
  })

  const truncatedStream = (text = 'partial') =>
    new ReadableStream({
      start(controller) {
        controller.enqueue(
          new TextEncoder().encode(
            'event: content_block_delta\ndata: ' +
              JSON.stringify({ delta: { type: 'text_delta', text } }) +
              '\n\nevent: message_'
          )
        )
        controller.close()
      }
    })

  it.each(['Enter', 'send button'])(
    'replays an unacknowledged draft via %s only once',
    async (action) => {
      const service = historyService()
      service.sendChatMessage.mockRejectedValueOnce(new Error('response lost'))
      const wrapper = mountConversation(service)
      await wrapper.setProps({ collectContext: () => ({ matchContext: { taskType: 'debug' } }) })
      await send(wrapper)
      const field = wrapper.get('textarea')
      expect(field.element.value).toBe('question')
      const original = service.sendChatMessage.mock.calls[0]
      if (action === 'Enter') await field.trigger('keydown', { key: 'Enter' })
      else await wrapper.get('.anticon-arrow-up').trigger('click')
      await flushPromises()
      expect(service.sendChatMessage.mock.calls[1]).toEqual(original)
      expect(wrapper.findComponent(MessageListStub).props('messages')).toMatchObject([
        { content: 'question' },
        { content: 'answer' }
      ])
      expect(field.element.value).toBe('')
      await send(wrapper)
      expect(service.sendChatMessage.mock.calls[2][3]).not.toBe(original[3])
      wrapper.unmount()
    }
  )

  it.each(['message', 'context'])(
    'allocates a fresh key when the %s changes after a network failure',
    async (change) => {
      const service = historyService()
      service.sendChatMessage.mockRejectedValueOnce(new Error('response lost'))
      const wrapper = mountConversation(service)
      let page = 'instances'
      await wrapper.setProps({ collectContext: () => ({ page }) })
      await send(wrapper)
      if (change === 'context') page = 'services'
      await send(wrapper, change === 'message' ? 'different' : 'question')
      const [first, second] = service.sendChatMessage.mock.calls
      expect(second[3]).not.toBe(first[3])
      expect(second[2]).toEqual({ page })
      wrapper.unmount()
    }
  )

  it.each([false, true])(
    'keeps the unconfirmed turn across history selections with prior turns (%s)',
    async (hasHistory) => {
      const service = historyService()
      const wrapper = mountConversation(service)
      const history = wrapper.findComponent(SessionHistoryModalStub)
      if (hasHistory) await send(wrapper, 'earlier')
      service.sendChatMessage.mockResolvedValueOnce(truncatedStream())
      await send(wrapper)
      const original = service.sendChatMessage.mock.calls.at(-1)!
      const field = wrapper.get('textarea')
      await field.setValue('new draft')
      const saved = wrapper.findComponent(MessageListStub).props('messages').slice(0, -2)
      const select = async (id: string) => {
        service.getSessionInfo.mockResolvedValueOnce({
          data: { session_id: id, messages: id === 'first' ? saved : [] }
        })
        await clickAction(wrapper, DEFAULT_AI_CHAT_LABELS.history)
        history.vm.$emit('loadSession', id)
        await flushPromises()
      }
      const list = () => wrapper.findComponent(MessageListStub).props('messages')
      await select('first')
      expect(list()).toMatchObject([
        ...saved,
        { content: 'question' },
        { type: 'error', content: expect.stringContaining('partial') }
      ])
      await select('other')
      expect(list()).toEqual([])
      expect(field.element.value).toBe('')
      await select('first')
      expect(list().at(-1).content).toContain('partial')
      expect(field.element.value).toBe('new draft')
      await wrapper.get('.retry-message').trigger('click')
      await flushPromises()
      expect(service.sendChatMessage.mock.calls.at(-1)).toEqual(original)
      expect(list()).toMatchObject([...saved, { content: 'question' }, { content: 'answer' }])
      expect(field.element.value).toBe('new draft')
      wrapper.unmount()
    }
  )

  it('does not add a second copy when history already contains the unacknowledged answer', async () => {
    const service = historyService()
    service.sendChatMessage.mockRejectedValueOnce(new Error('response lost'))
    const wrapper = mountConversation(service)
    await send(wrapper)
    await clickAction(wrapper, DEFAULT_AI_CHAT_LABELS.newChat)
    service.getSessionInfo.mockResolvedValue({
      data: {
        session_id: 'first',
        messages: [
          { id: '1', role: 'user', timestamp: 1, content: 'question' },
          { id: '2', role: 'assistant', timestamp: 2, content: 'answer' }
        ]
      }
    })
    wrapper.findComponent(SessionHistoryModalStub).vm.$emit('loadSession', 'first')
    await flushPromises()
    await wrapper.get('textarea').trigger('keydown', { key: 'Enter' })
    await flushPromises()
    expect(service.sendChatMessage.mock.calls[1]).toEqual(service.sendChatMessage.mock.calls[0])
    expect(wrapper.findComponent(MessageListStub).props('messages')).toMatchObject([
      { content: 'question' },
      { content: 'answer' }
    ])
    wrapper.unmount()
  })

  it.each(['', '   '])(
    'offers a retry for an initial stop without meaningful text (%j)',
    async (text) => {
      const service = historyService()
      service.sendChatMessage.mockResolvedValueOnce(
        text ? createMessageStream(text) : createEmptyStream()
      )
      const wrapper = mountConversation(service)
      await send(wrapper)
      const list = wrapper.findComponent(MessageListStub)
      expect(list.props('messages')[1]).toMatchObject({
        type: 'error',
        content: DEFAULT_AI_CHAT_LABELS.parseStreamError
      })
      await wrapper.get('.retry-message').trigger('click')
      await flushPromises()
      expect(service.sendChatMessage.mock.calls[1]).toEqual(service.sendChatMessage.mock.calls[0])
      expect(list.props('messages')).toMatchObject([{ content: 'question' }, { content: 'answer' }])
      wrapper.unmount()
    }
  )

  it('replaces temporary progress with a divergent replay fragment without concatenating versions', async () => {
    const service = historyService()
    service.sendChatMessage
      .mockResolvedValueOnce(truncatedStream('calling tools'))
      .mockResolvedValueOnce(truncatedStream('actual answer'))
    const wrapper = mountConversation(service)
    await send(wrapper)
    await wrapper.get('.retry-message').trigger('click')
    await flushPromises()
    expect(wrapper.findComponent(MessageListStub).props('messages')[1]).toMatchObject({
      type: 'error',
      content: DEFAULT_AI_CHAT_LABELS.parseStreamError + '\n\nactual answer'
    })
    wrapper.unmount()
  })

  it('keeps the streaming message ID on failure so the list preserves the reading position', async () => {
    const service = historyService()
    let stream!: ReadableStreamDefaultController<Uint8Array>
    service.sendChatMessage.mockResolvedValueOnce(
      new ReadableStream<Uint8Array>({
        start(controller) {
          stream = controller
        }
      })
    )
    const wrapper = mountConversation(service)
    await send(wrapper)
    stream.enqueue(
      new TextEncoder().encode(
        'event: content_block_delta\ndata: {"delta":{"type":"text_delta","text":"answer"}}\n\n'
      )
    )
    await flushPromises()
    const list = wrapper.findComponent(MessageListStub)
    const inFlight = list.props('messages')[1]
    expect(inFlight.content).toBe('answer')
    stream.close()
    await flushPromises()
    expect(list.props('messages')[1]).toMatchObject({ id: inFlight.id, type: 'error' })
    wrapper.unmount()
  })

  it('preserves a truncated reply through a 409 and replaces it once on successful replay', async () => {
    const service = historyService()
    service.sendChatMessage
      .mockResolvedValueOnce(truncatedStream())
      .mockRejectedValueOnce(new AIAPIError('INTERACTION_IN_PROGRESS', 409))
    const wrapper = mountConversation(service)
    await send(wrapper)
    const list = wrapper.findComponent(MessageListStub)
    expect(list.props('messages').slice(1)).toMatchObject([
      { type: 'error', content: DEFAULT_AI_CHAT_LABELS.parseStreamError + '\n\npartial' }
    ])
    await wrapper.find('.retry-message').trigger('click')
    await flushPromises()
    expect(list.props('messages')).toMatchObject([
      { content: 'question' },
      { type: 'error', content: 'INTERACTION_IN_PROGRESS\n\npartial' }
    ])
    await wrapper.find('.retry-message').trigger('click')
    await flushPromises()
    expect(list.props('messages')).toMatchObject([{ content: 'question' }, { content: 'answer' }])
    expect(new Set(service.sendChatMessage.mock.calls.map((call) => call[3])).size).toBe(1)
    wrapper.unmount()
  })

  it('keeps the partial answer visible during a pending retry and an empty replay', async () => {
    const service = historyService()
    let finish!: () => void
    service.sendChatMessage.mockResolvedValueOnce(truncatedStream()).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finish = () => resolve(createEmptyStream())
        })
    )
    const wrapper = mountConversation(service)
    await send(wrapper)
    const list = wrapper.findComponent(MessageListStub)
    await wrapper.find('.retry-message').trigger('click')
    await flushPromises()
    expect(list.props('messages')[1].content).toContain('partial')
    finish()
    await flushPromises()
    expect(list.props('messages')).toMatchObject([
      { content: 'question' },
      { type: 'error', content: DEFAULT_AI_CHAT_LABELS.parseStreamError + '\n\npartial' }
    ])
    wrapper.unmount()
  })

  it('does not shorten an interrupted answer when the replay stops early too', async () => {
    const service = historyService()
    let replay!: ReadableStreamDefaultController<Uint8Array>
    service.sendChatMessage.mockResolvedValueOnce(truncatedStream()).mockResolvedValueOnce(
      new ReadableStream<Uint8Array>({
        start(controller) {
          replay = controller
        }
      })
    )
    const wrapper = mountConversation(service)
    await send(wrapper)
    const list = wrapper.findComponent(MessageListStub)
    await wrapper.find('.retry-message').trigger('click')
    replay.enqueue(
      new TextEncoder().encode(
        'event: content_block_delta\ndata: {"delta":{"type":"text_delta","text":"pa"}}\n\n'
      )
    )
    await flushPromises()
    expect(list.props('messages')[1].content).toContain('partial')
    replay.close()
    await flushPromises()
    expect(list.props('messages')).toMatchObject([
      { content: 'question' },
      { type: 'error', content: DEFAULT_AI_CHAT_LABELS.parseStreamError + '\n\npartial' }
    ])
    wrapper.unmount()
  })

  it('does not carry unfinished text into another question', async () => {
    const service = historyService()
    service.sendChatMessage
      .mockResolvedValueOnce(truncatedStream())
      .mockRejectedValueOnce(new Error('offline'))
    const wrapper = mountConversation(service)
    await send(wrapper)
    await send(wrapper, 'another question')
    expect(
      wrapper
        .findComponent(MessageListStub)
        .props('messages')
        .map((m: { content: string }) => m.content)
    ).toEqual([
      'question',
      DEFAULT_AI_CHAT_LABELS.parseStreamError + '\n\npartial',
      'another question',
      'offline'
    ])
    wrapper.unmount()
  })

  it('aborts a chat request before response headers arrive on unmount', async () => {
    const service = historyService()
    const aborted = vi.fn()
    service.sendChatMessage.mockImplementationOnce(
      (_message, _id, _context, _key, signal: AbortSignal) =>
        new Promise((_resolve, reject) => {
          signal.addEventListener('abort', () => {
            aborted()
            reject(signal.reason)
          })
        })
    )
    const wrapper = mountConversation(service)
    await send(wrapper)
    expect(service.sendChatMessage).toHaveBeenCalledOnce()
    expect(aborted).not.toHaveBeenCalled()
    wrapper.unmount()
    await flushPromises()
    expect(aborted).toHaveBeenCalledOnce()
    expect(wrapper.emitted('request-accepted')).toBeUndefined()
  })

  it('cancels a pending reader when the authenticated drawer is unmounted', async () => {
    const service = historyService()
    const cancel = vi.fn()
    const stream = new ReadableStream({ cancel })
    service.sendChatMessage.mockResolvedValueOnce(stream)
    const wrapper = mountConversation(service)
    await send(wrapper)
    expect(stream.locked).toBe(true)
    wrapper.unmount()
    await flushPromises()
    expect(cancel).toHaveBeenCalledOnce()
    expect(stream.locked).toBe(false)
  })

  it('disables new chat and history until the response finishes', async () => {
    const service = historyService()
    let finish!: () => void
    service.sendChatMessage.mockResolvedValueOnce(
      new ReadableStream({
        start(controller) {
          finish = () => {
            controller.enqueue(new TextEncoder().encode('event: message_stop\ndata: {}\n\n'))
            controller.close()
          }
        }
      })
    )
    const wrapper = mountConversation(service)
    await send(wrapper)
    const controls = wrapper
      .findAll('button')
      .filter((button) =>
        [DEFAULT_AI_CHAT_LABELS.newChat, DEFAULT_AI_CHAT_LABELS.history].includes(
          button.text().trim()
        )
      )
    expect(controls).toHaveLength(2)
    for (const control of controls) expect(control.element.disabled).toBe(true)
    finish()
    await flushPromises()
    for (const control of controls) expect(control.element.disabled).toBe(false)
    wrapper.unmount()
  })

  it('shows update times in history and previews only the active conversation before deleting', async () => {
    const service = historyService()
    const earlier = '2025-01-02T12:00:00Z'
    const later = '2025-01-05T12:00:00Z'
    service.getSessions.mockResolvedValue([
      { session_id: 'other', created_at: earlier },
      { session_id: 'first', created_at: earlier, updated_at: later },
      { created_at: later }
    ])
    const wrapper = mount(AiChatDrawer, {
      props: { open: true, service },
      global: {
        stubs: {
          'a-drawer': DrawerStub,
          'a-modal': {
            props: ['open', 'visible'],
            template: '<section v-if="open || visible"><slot /></section>'
          },
          'a-button': { template: '<button><slot /></button>' },
          'a-list': { template: '<ul><slot /></ul>' },
          'a-list-item': { template: '<li><slot /></li>' },
          MessageList: MessageListStub
        }
      }
    })
    await send(wrapper, 'First question')
    await send(wrapper, 'Follow up')
    await clickAction(wrapper, DEFAULT_AI_CHAT_LABELS.history)
    const rows = wrapper.findAll('[data-session-id]')
    expect(rows.map((row) => row.attributes('data-session-id'))).toEqual(['first', 'other'])
    expect(rows[0].text()).toContain(new Date(later).toLocaleString())
    expect(rows[1].text()).toContain(new Date(earlier).toLocaleString())
    expect(wrapper.get('[data-testid="clear-chat"]').attributes('aria-haspopup')).toBe('dialog')
    expect(wrapper.get('button[aria-label$="#first"]').attributes('aria-haspopup')).toBe('dialog')
    await wrapper.get('button[aria-label$="#first"]').trigger('click')
    expect(wrapper.get('.preview').text()).toBe('First question')
    await wrapper.get('[data-testid="cancel-action"]').trigger('click')
    await wrapper.get('button[aria-label$="#other"]').trigger('click')
    expect(wrapper.get('.preview').text()).toBe(DEFAULT_AI_CHAT_LABELS.session + ' #other')
    expect(service.deleteSession).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('does not announce a dialog when clearing a local error without a session', async () => {
    const service = historyService()
    service.createSession.mockReset().mockResolvedValue('')
    const wrapper = mountConversation(service)
    await send(wrapper)
    const clear = wrapper.get('[data-testid="clear-chat"]')
    expect(clear.attributes('aria-haspopup')).toBeUndefined()
    await clear.trigger('click')
    expect(wrapper.find('[data-testid="confirm-action"]').exists()).toBe(false)
    expect(service.deleteSession).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('cancels all session operations when the signed-in drawer is unmounted', async () => {
    const service = historyService()
    const wrapper = mountConversation(service)
    await send(wrapper)
    const signal = service.createSession.mock.calls[0][0]
    expect(service.sendChatMessage.mock.calls[0][4]).not.toBe(signal)
    await clickAction(wrapper, DEFAULT_AI_CHAT_LABELS.history)
    expect(service.getSessions).toHaveBeenCalledWith(expect.any(AbortSignal))
    const history = wrapper.findComponent(SessionHistoryModalStub)
    service.getSessionInfo.mockResolvedValue({ data: { session_id: 'first', messages: [] } })
    history.vm.$emit('loadSession', 'first')
    await flushPromises()
    expect(service.getSessionInfo).toHaveBeenCalledWith('first', expect.any(AbortSignal))
    history.vm.$emit('deleteSession', 'first')
    await flushPromises()
    await wrapper.get('[data-testid="confirm-action"]').trigger('click')
    expect(service.deleteSession).toHaveBeenCalledWith('first', signal)
    expect(signal.aborted).toBe(false)
    wrapper.unmount()
    expect(signal.aborted).toBe(true)
  })

  it('does not reopen a history dialog when a pending lookup finishes after closing chat', async () => {
    const service = historyService()
    let finish!: () => void
    service.getSessions.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finish = () => resolve([])
        })
    )
    const wrapper = mountConversation(service)
    await clickAction(wrapper, DEFAULT_AI_CHAT_LABELS.history)
    await wrapper.setProps({ open: false })
    expect(service.getSessions.mock.calls[0][0].aborted).toBe(true)
    await wrapper.setProps({ open: true })
    const field = wrapper.get('textarea')
    expect(field.element.disabled).toBe(false)
    let complete!: () => void
    service.sendChatMessage.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          complete = () => resolve(createMessageStream('answer'))
        })
    )
    await send(wrapper)
    expect(service.sendChatMessage).toHaveBeenCalledOnce()
    finish()
    await flushPromises()
    expect(wrapper.findComponent(SessionHistoryModalStub).props('visible')).toBe(false)
    expect(field.element.disabled).toBe(true)
    complete()
    await flushPromises()
    expect(field.element.disabled).toBe(false)
    wrapper.unmount()
  })

  it('releases the composer on close and ignores late replay history', async () => {
    const service = historyService()
    service.sendChatMessage.mockRejectedValueOnce(new Error('interrupted'))
    let finish!: () => void
    service.getSessionInfo.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finish = () =>
            resolve({
              data: {
                session_id: 'first',
                messages: [
                  { role: 'user', content: 'question' },
                  { role: 'assistant', content: 'stale' }
                ]
              }
            })
        })
    )
    const wrapper = mountConversation(service)
    await send(wrapper)
    await wrapper.get('.retry-message').trigger('click')
    await flushPromises()
    expect(service.sendChatMessage).toHaveBeenCalledTimes(2)
    const signal = service.getSessionInfo.mock.calls[0][1] as AbortSignal
    await wrapper.setProps({ open: false })
    await wrapper.setProps({ open: true })
    expect(signal.aborted).toBe(true)
    expect(wrapper.get('textarea').element.disabled).toBe(false)
    await send(wrapper, 'next question')
    finish()
    await flushPromises()
    const rows = wrapper.findComponent(MessageListStub).props('messages')
    expect(rows.map((row: { content: string }) => row.content)).toEqual([
      'question',
      'answer',
      'next question',
      'answer'
    ])
    wrapper.unmount()
  })

  it('does not switch conversations after the user cancels a history selection', async () => {
    const service = historyService()
    let finish!: () => void
    service.getSessionInfo.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finish = () => resolve({ data: { session_id: 'old', messages: [] } })
        })
    )
    const wrapper = mountConversation(service)
    await send(wrapper)
    await wrapper.get('textarea').setValue('draft')
    await clickAction(wrapper, DEFAULT_AI_CHAT_LABELS.history)
    const history = wrapper.findComponent(SessionHistoryModalStub)
    history.vm.$emit('loadSession', 'old')
    await flushPromises()
    history.vm.$emit('update:visible', false)
    await flushPromises()
    expect(service.getSessionInfo.mock.calls[0][1].aborted).toBe(true)
    expect(wrapper.get('textarea').element.disabled).toBe(false)
    finish()
    await flushPromises()
    expect(wrapper.findComponent(MessageListStub).props('messages')[1].content).toBe('answer')
    expect(wrapper.get('textarea').element.value).toBe('draft')
    expect(wrapper.emitted('session-changed')).toBeUndefined()
    wrapper.unmount()
  })

  it('aborts an outstanding history read when the drawer is unmounted', async () => {
    const service = historyService()
    service.getSessions.mockReturnValueOnce(new Promise(() => {}))
    const wrapper = mountConversation(service)
    await clickAction(wrapper, DEFAULT_AI_CHAT_LABELS.history)
    wrapper.unmount()
    expect(service.getSessions.mock.calls[0][0].aborted).toBe(true)
  })

  it('allows returning to the unsent draft from an empty saved session before sending', async () => {
    const service = historyService()
    const wrapper = mountConversation(service)
    const field = wrapper.get('textarea')
    await field.setValue('local draft')
    service.getSessionInfo.mockResolvedValue({ data: { session_id: 'empty', messages: [] } })
    wrapper.findComponent(SessionHistoryModalStub).vm.$emit('loadSession', 'empty')
    await flushPromises()
    expect(field.element.value).toBe('')
    expect(wrapper.findComponent(MessageListStub).props('labels').welcomeMessage).toBe(
      'Session #empty'
    )
    const start = wrapper.get<HTMLButtonElement>('[data-testid="new-chat"]')
    expect(start.element.disabled).toBe(false)
    await start.trigger('click')
    expect(wrapper.findComponent(MessageListStub).props('labels').welcomeMessage).toBe(
      DEFAULT_AI_CHAT_LABELS.welcomeMessage
    )
    expect(field.element.value).toBe('local draft')
    expect(start.element.disabled).toBe(true)
    expect(service.createSession).not.toHaveBeenCalled()
    await send(wrapper, 'fresh question')
    expect(service.sendChatMessage.mock.calls[0][1]).toBe('first')
    wrapper.unmount()
  })

  it('allows opening history before sending the first message', async () => {
    const service = historyService()
    const wrapper = mountConversation(service)
    await clickAction(wrapper, DEFAULT_AI_CHAT_LABELS.history)
    expect(wrapper.findComponent(SessionHistoryModalStub).props('visible')).toBe(true)
    expect(service.createSession).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('switches only after loading the selected transcript and discards stale usage', async () => {
    const service = historyService()
    const error = vi.spyOn(message, 'error').mockImplementation(() => undefined as never)
    const saved = [{ id: '1', role: 'user', timestamp: 1, content: 'saved' }]
    service.getSessionInfo
      .mockResolvedValueOnce({ data: { session_id: 'old' } })
      .mockResolvedValueOnce({ data: { session_id: 'old', messages: saved } })
    service.sendChatMessage.mockResolvedValueOnce(
      createMessageStream('answer', { usage: { totalTokens: 135 } })
    )
    const wrapper = mountConversation(service)
    await send(wrapper)
    const history = wrapper.findComponent(SessionHistoryModalStub)
    const field = wrapper.get('textarea')
    await field.setValue('unsent')
    await clickAction(wrapper, DEFAULT_AI_CHAT_LABELS.history)
    expect(history.props('visible')).toBe(true)
    history.vm.$emit('loadSession', 'old')
    await flushPromises()
    expect(error).toHaveBeenCalledWith(DEFAULT_AI_CHAT_LABELS.loadSessionFailed)
    expect(wrapper.findComponent(MessageListStub).props('messages')[1].content).toBe('answer')
    expect(field.element.value).toBe('unsent')
    expect(wrapper.emitted('session-changed')).toBeUndefined()
    expect(wrapper.text()).toContain('135')
    history.vm.$emit('loadSession', 'old')
    await flushPromises()
    expect(history.props('visible')).toBe(false)
    expect(wrapper.findComponent(MessageListStub).props('messages')).toEqual(saved)
    expect(field.element.value).toBe('')
    expect(wrapper.text()).not.toContain('135')
    await send(wrapper, 'follow up')
    expect(service.sendChatMessage.mock.calls[1][1]).toBe('old')
  })

  it.each([true, false])(
    'confirms clearing only this session and resets its ID only on success (%s)',
    async (success) => {
      vi.spyOn(message, 'success').mockImplementation(() => undefined as never)
      vi.spyOn(message, 'error').mockImplementation(() => undefined as never)
      const service = historyService()
      if (!success) service.deleteSession.mockRejectedValueOnce(new Error('offline'))
      const wrapper = mountConversation(service)
      await send(wrapper)
      const field = wrapper.get('textarea')
      await field.setValue('draft to clear')
      await clickAction(wrapper, DEFAULT_AI_CHAT_LABELS.clearHistory)
      expect(service.deleteSession).not.toHaveBeenCalled()
      await wrapper.get('[data-testid="cancel-action"]').trigger('click')
      expect(service.deleteSession).not.toHaveBeenCalled()
      await clickAction(wrapper, DEFAULT_AI_CHAT_LABELS.clearHistory)
      await wrapper.get('[data-testid="confirm-action"]').trigger('click')
      await flushPromises()
      expect(service.deleteSession).toHaveBeenCalledWith('first', expect.any(AbortSignal))
      expect(field.element.value).toBe(success ? '' : 'draft to clear')
      expect(wrapper.findComponent(MessageListStub).props('messages')).toHaveLength(success ? 0 : 2)
      await send(wrapper, 'another question')
      expect(service.sendChatMessage.mock.calls[1][1]).toBe(success ? 'next' : 'first')
      wrapper.unmount()
    }
  )

  it('isolates message controls when different sessions return the same turn IDs', async () => {
    const service = historyService()
    service.getSessionInfo.mockImplementation(async (id: string) => ({
      data: {
        session_id: id,
        messages: [{ id: '1-assistant', role: 'assistant', timestamp: 1, content: id }]
      }
    }))
    const wrapper = mountConversation(service)
    const history = wrapper.findComponent(SessionHistoryModalStub)
    history.vm.$emit('loadSession', 'A')
    await flushPromises()
    const firstList = wrapper.findComponent(MessageListStub)
    history.vm.$emit('loadSession', 'B')
    await flushPromises()
    const secondList = wrapper.findComponent(MessageListStub)
    expect(secondList.vm).not.toBe(firstList.vm)
    expect(secondList.props('messages')[0].content).toBe('B')
    wrapper.unmount()
  })

  it('creates a session only on the first send, even after repeated new chat clicks', async () => {
    const service = historyService()
    const wrapper = mountConversation(service)
    const start = () => clickAction(wrapper, DEFAULT_AI_CHAT_LABELS.newChat)
    const newChat = wrapper.get<HTMLButtonElement>('[data-testid="new-chat"]')
    expect(newChat.element.disabled).toBe(true)
    await start()
    await start()
    expect(service.createSession).not.toHaveBeenCalled()
    await send(wrapper)
    const field = wrapper.get('textarea')
    await field.setValue('draft for first')
    expect(newChat.element.disabled).toBe(false)
    await start()
    expect(newChat.element.disabled).toBe(true)
    await start()
    expect(field.element.value).toBe('')
    expect(wrapper.findComponent(MessageListStub).props('messages')).toEqual([])
    expect(service.createSession).toHaveBeenCalledOnce()
    await send(wrapper, 'fresh question')
    expect(service.createSession).toHaveBeenCalledTimes(2)
    expect(service.sendChatMessage.mock.calls[1][1]).toBe('next')
    wrapper.unmount()
  })

  it('restores drafts by session and forgets inactive drafts only after a successful delete', async () => {
    vi.spyOn(message, 'success').mockImplementation(() => undefined as never)
    vi.spyOn(message, 'error').mockImplementation(() => undefined as never)
    const service = historyService()
    service.getSessionInfo.mockImplementation(async (id: string) => ({
      data: { session_id: id, messages: [] }
    }))
    service.deleteSession.mockRejectedValueOnce(new Error('offline'))
    const wrapper = mountConversation(service)
    const field = wrapper.get('textarea')
    const history = wrapper.findComponent(SessionHistoryModalStub)
    const open = async (id: string) => {
      history.vm.$emit('loadSession', id)
      await flushPromises()
    }
    const remove = async () => {
      history.vm.$emit('deleteSession', 'first')
      await flushPromises()
      await wrapper.get('[data-testid="confirm-action"]').trigger('click')
      await flushPromises()
    }
    await send(wrapper)
    await field.setValue('first draft')
    await open('second')
    expect(field.element.value).toBe('')
    await field.setValue('second draft')
    await remove()
    await open('first')
    expect(field.element.value).toBe('first draft')
    await open('second')
    expect(field.element.value).toBe('second draft')
    await remove()
    expect(field.element.value).toBe('second draft')
    // Simulate the service reusing the ID. No text from the deleted chat should remain.
    await open('first')
    expect(field.element.value).toBe('')
    wrapper.unmount()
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
      expect.stringMatching(/^[0-9a-f-]{36}$/),
      expect.any(AbortSignal)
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
    expect(key).toEqual(expect.stringMatching(/.+/))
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
        .mockResolvedValueOnce(createMessageStream('answer'))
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

    expect(wrapper.findComponent(ChatInputStub).props('showHistory')).toBe(false)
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

    expect(wrapper.findComponent(ChatInputStub).props('showHistory')).toBe(true)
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

  it.each([
    [{ response: { data: { message: 'Request unavailable' } } }, 'Request unavailable'],
    [{ response: { data: { error: { code: 12 } } } }, DEFAULT_AI_CHAT_LABELS.requestFailed],
    [new Error('Failed to fetch'), DEFAULT_AI_CHAT_LABELS.networkError]
  ] as const)(
    'renders a text error and keeps the rejected draft for %j',
    async (error, expected) => {
      const wrapper = mountDrawerWithMessages({
        createSession: vi.fn().mockResolvedValue('session-1'),
        sendChatMessage: vi.fn().mockRejectedValue(error)
      })
      const input = wrapper.findComponent(ChatInputStub)
      const draft = input.vm.$.exposed as { inputMessage: { value: string } }
      draft.inputMessage.value = 'try again'
      await input.find('.send-message').trigger('click')
      await flushPromises()
      expect(wrapper.text()).toContain(expected)
      expect(draft.inputMessage.value).toBe('try again')
      wrapper.unmount()
    }
  )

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
        .mockResolvedValueOnce(createMessageStream('answer'))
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
      sendChatMessage: vi.fn().mockResolvedValue(createMessageStream('answer'))
    }
    const wrapper = mountDrawer(service)
    const messages = () => wrapper.findComponent(MessageListStub).props('messages')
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
    expect(messages()).toMatchObject([{ type: 'error' }])
    expect(composer.inputMessage.value).toBe('first send')
    await wrapper.get('.retry-message').trigger('click')
    await flushPromises()
    expect(service.createSession).toHaveBeenCalledTimes(2)
    expect(service.sendChatMessage).toHaveBeenCalledOnce()
    expect(messages()).toMatchObject([
      { role: 'user', content: 'first send' },
      { role: 'assistant', content: 'answer' }
    ])
    expect(messages()).not.toContainEqual(expect.objectContaining({ type: 'error' }))
    wrapper.unmount()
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
    const wrapper = mountConversation(service)
    try {
      await send(wrapper)
      expect(warning).toHaveBeenCalledWith(DEFAULT_AI_CHAT_LABELS.persistenceDegraded)
      expect(service.sendChatMessage).toHaveBeenCalledOnce()
      expect(wrapper.findComponent(MessageListStub).props('messages')).toMatchObject([
        { role: 'user', content: 'question' },
        { role: 'assistant', content: 'answer remains visible' }
      ])
    } finally {
      wrapper.unmount()
    }
  })
})

describe('reply interruption', () => {
  afterEach(() => {
    vi.useRealTimers()
  })

  it.each(['manual', 'timeout'])(
    'releases a stalled stream on %s, preserving partial text and retry key',
    async (mode) => {
      vi.useFakeTimers()
      const service = historyService()
      let controller!: ReadableStreamDefaultController<Uint8Array>
      const cancel = vi.fn()
      service.sendChatMessage.mockResolvedValueOnce(
        new ReadableStream({
          start(c) {
            controller = c
          },
          cancel
        })
      )
      const wrapper = mountConversation(service)
      try {
        await wrapper.setProps({ streamIdleTimeoutMs: 1000 })
        await send(wrapper)
        const chunk =
          'event: content_block_delta\ndata: {"delta":{"type":"text_delta","text":"partial text"}}\n\n'
        await vi.advanceTimersByTimeAsync(800)
        controller.enqueue(new TextEncoder().encode(chunk))
        await flushPromises()
        await vi.advanceTimersByTimeAsync(800)
        expect(cancel).not.toHaveBeenCalled()
        if (mode === 'manual') await wrapper.get('[data-testid="stop-reply"]').trigger('click')
        else await vi.advanceTimersByTimeAsync(200)
        await flushPromises()
        expect(cancel).toHaveBeenCalledOnce()
        expect(wrapper.get('textarea').element.disabled).toBe(false)
        expect(wrapper.find('[data-testid="stop-reply"]').exists()).toBe(false)
        const failure = wrapper.findComponent(MessageListStub).props('messages').at(-1)
        expect(failure.type).toBe('error')
        expect(failure.content).toContain('partial text')
        expect(failure.content).toContain(
          mode === 'manual'
            ? DEFAULT_AI_CHAT_LABELS.replyStopped
            : DEFAULT_AI_CHAT_LABELS.replyTimedOut
        )
        await wrapper.get('.retry-message').trigger('click')
        await flushPromises()
        const [a, b] = service.sendChatMessage.mock.calls
        expect(a[3]).toBe(b[3])
        expect(a[4].aborted).toBe(true)
        expect(b[4].aborted).toBe(false)
        expect(wrapper.findComponent(MessageListStub).props('messages')).toMatchObject([
          { content: 'question' },
          { content: 'answer' }
        ])
      } finally {
        wrapper.unmount()
      }
    }
  )

  it('cancels a header wait without consuming the draft or aborting future sends', async () => {
    const service = historyService()
    service.sendChatMessage.mockImplementationOnce(
      (...args: unknown[]) =>
        new Promise((_, reject) => {
          const signal = args[4] as AbortSignal
          signal.addEventListener('abort', () => reject(signal.reason))
        })
    )
    const wrapper = mountConversation(service)
    await send(wrapper)
    await wrapper.get('[data-testid="stop-reply"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('textarea').element.value).toBe('question')
    await send(wrapper)
    expect(service.sendChatMessage.mock.calls[1][3]).toBe(service.sendChatMessage.mock.calls[0][3])
    expect(service.createSession.mock.calls[0][0].aborted).toBe(false)
    wrapper.unmount()
  })
})

it.each(['current', 'return', 'no switch'])(
  'reconciles newer turns without comparing repeated text on replay (%s)',
  async (path) => {
    const service = historyService()
    const wrapper = mountConversation(service)
    try {
      service.sendChatMessage.mockRejectedValueOnce(new Error('response lost'))
      await send(wrapper)
      const pair = (id: number, question: string) => [
        { id: id + '-user', role: 'user', timestamp: id, content: question },
        { id: id + '-assistant', role: 'assistant', timestamp: id, content: 'reply ' + id }
      ]
      const server = [...pair(1, 'question'), ...pair(2, 'question'), ...pair(3, 'newer')]
      service.getSessionInfo.mockResolvedValue({ data: { session_id: 'first', messages: server } })
      if (path === 'return') await clickAction(wrapper, DEFAULT_AI_CHAT_LABELS.newChat)
      const list = () => wrapper.findComponent(MessageListStub).props('messages')
      if (path !== 'no switch') {
        wrapper.findComponent(SessionHistoryModalStub).vm.$emit('loadSession', 'first')
        await flushPromises()
        expect(list().slice(0, -1)).toEqual(server)
        expect(list().at(-1).type).toBe('error')
      }
      await wrapper.get('textarea').setValue('unrelated draft')
      await wrapper.get('.retry-message').trigger('click')
      await flushPromises()
      expect(list()).toEqual(server)
      expect(wrapper.get('textarea').element.value).toBe('unrelated draft')
      await send(wrapper, 'follow up')
      expect(list().slice(0, -2)).toEqual(server)
    } finally {
      wrapper.unmount()
    }
  }
)

it('keeps a successful replay when refreshing the history fails', async () => {
  const service = historyService()
  service.sendChatMessage.mockRejectedValueOnce(new Error('lost response'))
  service.getSessionInfo.mockRejectedValueOnce(new Error('offline'))
  const wrapper = mountConversation(service)
  try {
    await send(wrapper)
    await send(wrapper)
    expect(wrapper.findComponent(MessageListStub).props('messages')).toMatchObject([
      { content: 'question' },
      { content: 'answer' }
    ])
    expect(wrapper.get('textarea').element.disabled).toBe(false)
  } finally {
    wrapper.unmount()
  }
})

it.each([true, false])(
  'pairs the original question after an offline history refresh (already stored %s)',
  async (stored) => {
    const service = historyService()
    const wrapper = mountConversation(service)
    try {
      service.sendChatMessage.mockRejectedValueOnce(new Error('lost response'))
      await send(wrapper)
      const server = [
        { id: '1-user', role: 'user', timestamp: 1, content: stored ? 'question' : 'other tab' },
        { id: '1-assistant', role: 'assistant', timestamp: 1, content: 'already stored' }
      ]
      service.getSessionInfo
        .mockResolvedValueOnce({ data: { session_id: 'first', messages: server } })
        .mockRejectedValueOnce(new Error('offline'))
      wrapper.findComponent(SessionHistoryModalStub).vm.$emit('loadSession', 'first')
      await flushPromises()
      service.sendChatMessage.mockResolvedValueOnce({
        stream: createMessageStream('replayed'),
        userMessageId: stored ? '1-user' : '2-user'
      })
      await wrapper.get('.retry-message').trigger('click')
      await flushPromises()
      const rows = wrapper.findComponent(MessageListStub).props('messages')
      if (stored) expect(rows).toEqual(server)
      else
        expect(rows).toMatchObject([
          ...server,
          { role: 'user', content: 'question' },
          { role: 'assistant', content: 'replayed' }
        ])
    } finally {
      wrapper.unmount()
    }
  }
)

describe('Reconcile deletion after a lost response', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })
  it.each([true, false])(
    'does not use a confirmed absent conversation (absent=%s)',
    async (absent) => {
      vi.spyOn(message, 'error').mockImplementation(vi.fn())
      vi.spyOn(message, 'success').mockImplementation(vi.fn())
      const service = historyService()
      const detail = () => ({ data: { session_id: 'first', messages: [] } })
      const notFound = Object.assign(new Error('not accessible'), {
        response: { status: 404, data: { code: 'RESOURCE_NOT_ACCESSIBLE' } }
      })
      service.deleteSession
        .mockRejectedValueOnce(new Error('response lost'))
        .mockRejectedValueOnce(absent ? notFound : new Error('offline'))
      service.getSessions.mockResolvedValue(absent ? [] : [{ session_id: 'first' }])
      service.getSessionInfo.mockImplementation(async () => {
        if (absent) throw notFound
        return detail()
      })
      const wrapper = mountConversation(service)
      try {
        await send(wrapper, 'first question')
        const remove = async () => {
          await wrapper.get('[data-testid="clear-chat"]').trigger('click')
          await wrapper.get('[data-testid="confirm-action"]').trigger('click')
          await flushPromises()
        }
        await remove()
        if (wrapper.findComponent(MessageListStub).props('messages').length) await remove()
        await send(wrapper, 'next question')
        const later = service.sendChatMessage.mock.calls.slice(1).map((args) => args[1])
        if (absent) expect(later).not.toContain('first')
        else expect(later).toEqual(['first'])
      } finally {
        wrapper.unmount()
      }
    }
  )
})

describe('Interrupted and concurrent conversations', () => {
  const pair = (id: number, q: string, a: string) => [
    { id: id + '-user', role: 'user', content: q, timestamp: id },
    { id: id + '-assistant', role: 'assistant', content: a, timestamp: id }
  ]
  const read = (wrapper: ReturnType<typeof mountConversation>) =>
    wrapper.findComponent(MessageListStub).props('messages') as {
      role: string
      content: string
      type?: string
    }[]
  const reopen = async (wrapper: ReturnType<typeof mountConversation>) => {
    wrapper.findComponent(SessionHistoryModalStub).vm.$emit('loadSession', 'first')
    await flushPromises()
  }
  it('identifies what the retry button will send when another tab added a different question', async () => {
    const service = historyService()
    service.sendChatMessage.mockRejectedValueOnce(new Error('offline'))
    const wrapper = mountConversation(service)
    try {
      await send(wrapper, 'Q1 offline')
      await wrapper.get('textarea').setValue('Q3 draft')
      service.getSessionInfo.mockResolvedValueOnce({
        data: { session_id: 'first', messages: pair(2, 'Q2 other tab', 'A2') }
      })
      await reopen(wrapper)
      const rows = read(wrapper)
      expect(rows.at(-1)?.type).toBe('error')
      expect(rows.slice(-2).some((row) => row.content.includes('Q1 offline'))).toBe(true)
    } finally {
      wrapper.unmount()
    }
  })

  it('retires the interrupted state once history contains the exact completed pair', async () => {
    const service = historyService()
    const wrapper = mountConversation(service)
    try {
      service.sendChatMessage.mockResolvedValueOnce({
        userMessageId: '1-user',
        stream: new ReadableStream({
          start(controller) {
            controller.enqueue(
              new TextEncoder().encode(
                'event: content_block_delta\ndata: {"delta":{"type":"text_delta","text":"part"}}\n\n'
              )
            )
            controller.close()
          }
        })
      })
      await send(wrapper, 'Q1')
      expect(read(wrapper).at(-1)?.type).toBe('error')
      const messages = [...pair(1, 'Q1', 'A1 full'), ...pair(2, 'Q2', 'A2')]
      service.getSessionInfo.mockResolvedValueOnce({ data: { session_id: 'first', messages } })
      await reopen(wrapper)
      expect(read(wrapper).map((row) => row.content)).toEqual(['Q1', 'A1 full', 'Q2', 'A2'])
    } finally {
      wrapper.unmount()
    }
  })

  it.each([true, false])(
    'retains an earlier response across a later replay, degraded=%s',
    async (degraded) => {
      const service = historyService()
      const wrapper = mountConversation(service)
      try {
        service.sendChatMessage.mockResolvedValueOnce({
          userMessageId: '1-user',
          stream: createMessageStream(
            'A1 only copy',
            degraded
              ? {
                  degraded: true,
                  degradation_reason: 'PERSISTENCE_UNAVAILABLE'
                }
              : undefined
          )
        })
        await send(wrapper, 'Q1')
        expect(read(wrapper).at(-1)?.content).toBe('A1 only copy')
        service.sendChatMessage.mockRejectedValueOnce(new Error('response lost'))
        await send(wrapper, 'Q2')
        service.sendChatMessage.mockResolvedValueOnce({
          userMessageId: '2-user',
          stream: createMessageStream('A2')
        })
        const messages = [
          ...(degraded ? [] : pair(1, 'Q1', 'A1 only copy')),
          ...pair(2, 'Q2', 'A2')
        ]
        service.getSessionInfo.mockResolvedValueOnce({ data: { session_id: 'first', messages } })
        await wrapper.get('.retry-message').trigger('click')
        await flushPromises()
        expect(read(wrapper).map((row) => row.content)).toEqual(['Q1', 'A1 only copy', 'Q2', 'A2'])
      } finally {
        wrapper.unmount()
      }
    }
  )

  it.each(['Check latency', 'Check errors'])(
    'retains the independent B draft %s while retrying A',
    async (draft) => {
      const service = historyService()
      const wrapper = mountConversation(service)
      try {
        let current = 'A'
        await wrapper.setProps({
          collectContext: () => ({ matchContext: { projectRef: current } })
        })
        service.sendChatMessage.mockResolvedValueOnce(createEmptyStream())
        await send(wrapper, 'Check latency')
        expect(wrapper.get('textarea').element.value).toBe('')
        current = 'B'
        await wrapper.get('textarea').setValue(draft)
        await wrapper.get('.retry-message').trigger('click')
        await flushPromises()
        expect(service.sendChatMessage.mock.calls[1][2]).toEqual({
          matchContext: { projectRef: 'A' }
        })
        expect(wrapper.get('textarea').element.value).toBe(draft)
      } finally {
        wrapper.unmount()
      }
    }
  )
})
describe('Same session history after retry', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })
  for (const refresh of ['same session', 'failed read']) {
    it('preserves the reader and earlier message nodes on ' + refresh, async () => {
      vi.spyOn(message, 'warning').mockImplementation(vi.fn())
      vi.spyOn(message, 'error').mockImplementation(vi.fn())
      const service = historyService()
      const list = '1. Check config\n2. Confirm hosts\n3. Reload service'
      const rows = ['Review release', list, 'Check latency', 'ok'].map((content, index) => {
        const role = index % 2 ? 'assistant' : 'user'
        return { content, role, id: 1 + Math.floor(index / 2) + '-' + role, timestamp: index }
      })
      let release!: () => void
      const paused = new Promise<void>((resolve) => {
        release = resolve
      })
      service.sendChatMessage
        .mockResolvedValueOnce({ stream: createMessageStream(list), userMessageId: '1-user' })
        .mockRejectedValueOnce(new Error('offline'))
        .mockResolvedValueOnce({ stream: createMessageStream('ok'), userMessageId: '2-user' })
      service.getSessionInfo.mockImplementationOnce(async () => {
        await paused
        if (refresh === 'failed read') throw new Error('offline')
        return { data: { session_id: 'first', messages: rows } }
      })
      const wrapper = mount(AiChatDrawer, {
        props: { open: true, service },
        global: {
          stubs: {
            'a-drawer': DrawerStub,
            'a-modal': true,
            'a-button': { template: '<button><slot /></button>' },
            SessionHistoryModal: SessionHistoryModalStub
          }
        }
      })
      try {
        const ask = async (question: string) => {
          const field = wrapper.get('textarea')
          await field.setValue(question)
          await field.trigger('keydown', { key: 'Enter' })
          await flushPromises()
        }
        await ask('Review release')
        const firstAnswer = wrapper.get('.markdown-body').element
        await ask('Check latency')
        await wrapper
          .findAll('button')
          .find((btn) => btn.text().trim() === DEFAULT_AI_CHAT_LABELS.retry)!
          .trigger('click')
        await flushPromises()
        expect(service.getSessionInfo).toHaveBeenCalledTimes(1)
        expect(wrapper.get('.markdown-body').element).toBe(firstAnswer)
        const scroller = wrapper.getComponent(MessageList)
        Object.defineProperties(scroller.element, {
          scrollHeight: { value: 800 },
          clientHeight: { value: 300 }
        })
        scroller.element.scrollTop = 50
        await scroller.trigger('scroll')
        release()
        await flushPromises()
        expect(scroller.props('messages')).toHaveLength(4)
        expect(wrapper.text()).toContain('ok')
        expect(scroller.element.scrollTop).toBe(50)
        expect(wrapper.get('.markdown-body').element).toBe(firstAnswer)
      } finally {
        release()
        wrapper.unmount()
      }
    })
  }
})

describe('Conversation state boundaries', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })
  it('reuses the creation key and clears the draft only after a successful retry', async () => {
    vi.spyOn(message, 'error').mockImplementation(vi.fn())
    const service = historyService()
    service.createSession
      .mockReset()
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValue('first')
    const wrapper = mountConversation(service)
    try {
      const draft = wrapper.get('textarea')
      await send(wrapper)
      expect(draft.element.value).toBe('question')

      await wrapper.get('.retry-message').trigger('click')
      await flushPromises()
      const keys = service.createSession.mock.calls.map((call) => call[1])
      expect(keys[0]).toBeTruthy()
      expect(keys).toEqual([keys[0], keys[0]])
      expect(service.sendChatMessage).toHaveBeenCalledOnce()
      expect(draft.element.value).toBe('')
    } finally {
      wrapper.unmount()
    }
  })

  it('dismisses a removal before the confirmation has taken focus, leaving history open', async () => {
    const service = historyService()
    service.getSessions.mockResolvedValue([{ session_id: 'first', title: 'Delete me' }])
    const wrapper = mountConversation(service)
    try {
      await send(wrapper)
      await clickAction(wrapper, DEFAULT_AI_CHAT_LABELS.history)
      const history = wrapper.findComponent(SessionHistoryModalStub)
      history.vm.$emit('deleteSession', 'first')
      await flushPromises()
      expect(wrapper.find('[data-testid="confirm-action"]').exists()).toBe(true)
      const escape = new KeyboardEvent('keydown', {
        key: 'Escape',
        bubbles: true,
        cancelable: true
      })
      document.dispatchEvent(escape)
      await flushPromises()
      expect(escape.defaultPrevented).toBe(true)
      expect(wrapper.find('[data-testid="confirm-action"]').exists()).toBe(false)
      expect(history.props('visible')).toBe(true)
      expect(service.deleteSession).not.toHaveBeenCalled()
    } finally {
      wrapper.unmount()
    }
  })

  it('keeps tool progress out of a JSON answer, even when the answer contains progress-like text', async () => {
    const answer = JSON.stringify({ text: '正在调用工具…' })
    const service = historyService()
    const stream = createMessageStream(answer)
    service.sendChatMessage.mockResolvedValueOnce(
      new ReadableStream({
        async start(controller) {
          controller.enqueue(new TextEncoder().encode('event: tool_progress\ndata: {}\n\n'))
          const reader = stream.getReader()
          for (;;) {
            const { value, done } = await reader.read()
            if (done) break
            controller.enqueue(value)
          }
          controller.close()
        }
      })
    )
    const wrapper = mountConversation(service)
    try {
      await send(wrapper)
      expect(wrapper.findComponent(MessageListStub).props('messages').at(-1).content).toEqual(
        answer
      )
    } finally {
      wrapper.unmount()
    }
  })
})

describe('Drafts and history across tabs and retries', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })
  const notify = () =>
    window.dispatchEvent(
      new StorageEvent('storage', {
        key: 'dubbo-admin:chat-change',
        newValue: 'refresh'
      })
    )
  it('refreshes the current transcript without consuming the composer or publishing data', async () => {
    const service = historyService()
    const publish = vi.spyOn(Storage.prototype, 'setItem')
    const wrapper = mountConversation(service)
    try {
      await send(wrapper, 'first')
      expect(publish).toHaveBeenCalledWith('dubbo-admin:chat-change', 'refresh')
      const draft = wrapper.get('textarea')
      await draft.setValue('third')
      const before = wrapper.emitted('restore-context')?.length ?? 0
      const messages = ['first', 'answer', 'second', 'other reply'].map((content, i) => ({
        id: String(i),
        role: i % 2 ? 'assistant' : 'user',
        content,
        timestamp: i
      }))
      service.getSessionInfo.mockResolvedValueOnce({ data: { session_id: 'first', messages } })
      notify()
      await flushPromises()
      expect(wrapper.findComponent(MessageListStub).props('messages')).toEqual(messages)
      expect(draft.element.value).toBe('third')
      expect(wrapper.emitted('restore-context')?.length ?? 0).toBe(before)
      expect(service.sendChatMessage).toHaveBeenCalledOnce()
    } finally {
      wrapper.unmount()
    }
    notify()
    expect(service.getSessionInfo).toHaveBeenCalledOnce()
  })
  it.each(['notification', 'failed send'])(
    'keeps a draft for manual resubmission after deletion via %s',
    async (mode) => {
      vi.spyOn(message, 'warning').mockImplementation(vi.fn())
      const service = historyService()
      const wrapper = mountConversation(service)
      try {
        await send(wrapper)
        const draft = wrapper.get('textarea')
        await draft.setValue('unsent')
        if (mode === 'notification') {
          service.getSessionInfo.mockRejectedValueOnce(
            new AIAPIError('RESOURCE_NOT_ACCESSIBLE', 404)
          )
          notify()
        } else {
          service.sendChatMessage.mockRejectedValueOnce(
            new AIAPIError('RESOURCE_NOT_ACCESSIBLE', 400)
          )
          await draft.trigger('keydown', { key: 'Enter' })
        }
        await flushPromises()
        expect(wrapper.findComponent(MessageListStub).props('messages')).toEqual([])
        expect(draft.element.value).toBe('unsent')
        expect(service.createSession).toHaveBeenCalledOnce()
        await draft.trigger('keydown', { key: 'Enter' })
        await flushPromises()
        expect(service.sendChatMessage.mock.calls.at(-1)?.slice(0, 2)).toEqual(['unsent', 'next'])
      } finally {
        wrapper.unmount()
      }
    }
  )
  it('does not discard a valid transcript on a gateway 404', async () => {
    const service = historyService()
    const wrapper = mountConversation(service)
    try {
      await send(wrapper)
      service.sendChatMessage.mockRejectedValueOnce(new AIAPIError('REQUEST_FAILED', 404))
      await send(wrapper, 'next')
      const rows = wrapper.findComponent(MessageListStub).props('messages')
      expect(rows[1].content).toBe('answer')
      expect(rows.at(-1).type).toBe('error')
    } finally {
      wrapper.unmount()
    }
  })

  const rows = (wrapper: ReturnType<typeof mountConversation>) =>
    wrapper.findComponent(MessageListStub).props('messages') as { role: string; content: string }[]
  const load = async (wrapper: ReturnType<typeof mountConversation>, id = 'first') => {
    wrapper.findComponent(SessionHistoryModalStub).vm.$emit('loadSession', id)
    await flushPromises()
  }
  const pair = (id: number, q: string) => [
    { id: id + '-user', role: 'user', content: q, timestamp: id },
    { id: id + '-assistant', role: 'assistant', content: 'answer ' + id, timestamp: id }
  ]
  const reply = (id: number, local = false) => ({
    userMessageId: id + '-user',
    stream: createMessageStream(
      'answer ' + id,
      local ? { degraded: true, degradation_reason: 'PERSISTENCE_UNAVAILABLE' } : undefined
    )
  })

  it.each([false, true])(
    'keeps a partial answer across a follow-up and refresh until history confirms it (saved=%s)',
    async (saved) => {
      const service = historyService()
      const stream = new ReadableStream({
        start(controller) {
          controller.enqueue(
            new TextEncoder().encode(
              'event: content_block_delta\ndata: {"delta":{"type":"text_delta","text":"partial A1"}}\n\n' +
                'event: error\ndata: {"error":{"message":"failed to complete turn"}}\n\n'
            )
          )
          controller.close()
        }
      })
      service.sendChatMessage
        .mockResolvedValueOnce({ userMessageId: '1-user', stream })
        .mockResolvedValueOnce(reply(2))
      const wrapper = mountConversation(service)
      try {
        await send(wrapper, 'Q1')
        await send(wrapper, 'Q2')
        expect(rows(wrapper)[1].content).toContain('partial A1')
        const history = [...(saved ? pair(1, 'Q1') : []), ...pair(2, 'Q2')]
        service.getSessionInfo.mockResolvedValue({
          data: { session_id: 'first', messages: history }
        })
        notify()
        await flushPromises()
        expect(service.getSessionInfo).toHaveBeenCalled()
        expect(rows(wrapper).map((m) => m.content)).toEqual([
          'Q1',
          saved ? 'answer 1' : expect.stringContaining('partial A1'),
          'Q2',
          'answer 2'
        ])
      } finally {
        wrapper.unmount()
      }
    }
  )

  it('orders a local answer after a saved turn even when the gateway lost its headers', async () => {
    vi.spyOn(message, 'warning').mockImplementation(vi.fn())
    const service = historyService()
    service.sendChatMessage
      .mockRejectedValueOnce(new AIAPIError('REQUEST_FAILED', 502))
      .mockResolvedValueOnce({ ...reply(2, true), completedTurns: 1 })
    const wrapper = mountConversation(service)
    try {
      await send(wrapper, 'Q1')
      await send(wrapper, 'Q2')
      // Another tab submitted the same question later. Its answer still belongs last.
      const history = [...pair(1, 'Q1'), ...pair(3, 'Q1')]
      service.getSessionInfo.mockResolvedValue({ data: { session_id: 'first', messages: history } })
      notify()
      await flushPromises()
      expect(rows(wrapper).map((m) => m.content)).toEqual([
        'Q1',
        'answer 1',
        'Q2',
        'answer 2',
        'Q1',
        'answer 3'
      ])
    } finally {
      wrapper.unmount()
    }
  })

  it.each([true, false])(
    'orders local answers after an interrupted turn only if history confirms it (saved=%s)',
    async (saved) => {
      vi.spyOn(message, 'warning').mockImplementation(vi.fn())
      const service = historyService()
      service.sendChatMessage
        .mockResolvedValueOnce({
          userMessageId: '1-user',
          stream: new ReadableStream({ start: (controller) => controller.close() })
        })
        .mockResolvedValueOnce(reply(2, true))
        .mockResolvedValueOnce(reply(3, true))
      const wrapper = mountConversation(service)
      try {
        await send(wrapper, 'Q1')
        await send(wrapper, 'Q2')
        await send(wrapper, 'Q3')
        await clickAction(wrapper, DEFAULT_AI_CHAT_LABELS.newChat)
        const history = [...(saved ? pair(1, 'Q1') : []), ...pair(4, 'Q4')]
        service.getSessionInfo.mockResolvedValue({
          data: { session_id: 'first', messages: history }
        })
        await load(wrapper)
        await load(wrapper)
        expect(rows(wrapper).map((m) => m.content)).toEqual([
          ...(saved ? ['Q1', 'answer 1'] : []),
          'Q2',
          'answer 2',
          'Q3',
          'answer 3',
          'Q4',
          'answer 4'
        ])
        expect(service.sendChatMessage).toHaveBeenCalledTimes(3)
      } finally {
        wrapper.unmount()
      }
    }
  )

  it('keeps a local-only answer in order after a rejected project selection', async () => {
    vi.spyOn(message, 'warning').mockImplementation(vi.fn())
    const service = historyService()
    service.sendChatMessage
      .mockResolvedValueOnce(reply(1))
      .mockRejectedValueOnce(new AIAPIError('RESOURCE_NOT_ACCESSIBLE', 404))
      .mockResolvedValueOnce(reply(2, true))
      .mockResolvedValueOnce(reply(3))
    const wrapper = mountConversation(service)
    try {
      let projectRef: string | undefined
      await wrapper.setProps({ collectContext: () => ({ matchContext: { projectRef } }) })
      await send(wrapper, 'Q1')
      projectRef = 'project-a'
      await send(wrapper, 'Q2')
      projectRef = 'project-b'
      await wrapper.get('textarea').trigger('keydown', { key: 'Enter' })
      await flushPromises()
      projectRef = undefined
      await send(wrapper, 'Q3')

      await clickAction(wrapper, DEFAULT_AI_CHAT_LABELS.newChat)
      service.getSessionInfo.mockResolvedValueOnce({
        data: { session_id: 'first', messages: [...pair(1, 'Q1'), ...pair(3, 'Q3')] }
      })
      await load(wrapper)
      expect(rows(wrapper).map((m) => m.content)).toEqual([
        'Q1',
        'answer 1',
        'Q2',
        'answer 2',
        'Q3',
        'answer 3'
      ])
    } finally {
      wrapper.unmount()
    }
  })

  it('keeps the session, draft and local answer when the selected project becomes unavailable', async () => {
    vi.spyOn(message, 'warning').mockImplementation(vi.fn())
    const service = historyService()
    service.sendChatMessage
      .mockResolvedValueOnce(
        createMessageStream('local answer', {
          degraded: true,
          degradation_reason: 'PERSISTENCE_UNAVAILABLE'
        })
      )
      .mockRejectedValueOnce(new AIAPIError('RESOURCE_NOT_ACCESSIBLE', 404))
    const wrapper = mountConversation(service)
    try {
      await send(wrapper, 'first question')
      let projectRef = 'project-a'
      await wrapper.setProps({ collectContext: () => ({ matchContext: { projectRef } }) })
      await send(wrapper, 'follow-up')
      const draft = wrapper.get('textarea')
      expect(draft.element.value).toBe('follow-up')
      expect(rows(wrapper)[1]?.content).toBe('local answer')
      expect(rows(wrapper).at(-1)?.content).toContain(DEFAULT_AI_CHAT_LABELS.retrySelection)

      projectRef = 'project-b'
      await draft.trigger('keydown', { key: 'Enter' })
      await flushPromises()
      expect(service.createSession).toHaveBeenCalledOnce()
      expect(service.sendChatMessage.mock.calls.at(-1)?.slice(0, 3)).toEqual([
        'follow-up',
        'first',
        { matchContext: { projectRef: 'project-b' } }
      ])
      await clickAction(wrapper, DEFAULT_AI_CHAT_LABELS.newChat)
      service.getSessionInfo.mockResolvedValueOnce({
        data: { session_id: 'first', messages: pair(2, 'follow-up') }
      })
      await load(wrapper)
      expect(rows(wrapper).map((row) => row.content)).toContain('local answer')
    } finally {
      wrapper.unmount()
    }
  })

  it.each(['create', 'chat'])(
    'identifies the exact question and selection in a %s failure after the field changed',
    async (mode) => {
      vi.spyOn(message, 'error').mockImplementation(vi.fn())
      const service = historyService()
      if (mode === 'create')
        service.createSession
          .mockReset()
          .mockRejectedValueOnce(new Error('offline'))
          .mockResolvedValue('first')
      else service.sendChatMessage.mockRejectedValueOnce(new Error('offline'))
      const wrapper = mountConversation(service)
      try {
        let projectRef = 'project-a'
        await wrapper.setProps({
          collectContext: () => ({ matchContext: { projectRef, taskType: 'diagnosis' } })
        })
        await send(wrapper, 'Q1 original')
        projectRef = 'project-b'
        await wrapper.get('textarea').setValue('Q2 new')
        const error = rows(wrapper).at(-1)?.content
        expect(error).toContain('Q1 original')
        expect(error).toContain('project-a / diagnosis')
        expect(error).not.toContain('project-b')
        await wrapper.get('.retry-message').trigger('click')
        await flushPromises()
        expect(service.sendChatMessage.mock.calls.at(-1)?.slice(0, 3)).toEqual([
          'Q1 original',
          'first',
          { matchContext: { projectRef: 'project-a', taskType: 'diagnosis' } }
        ])
        expect(wrapper.get('textarea').element.value).toBe('Q2 new')
      } finally {
        wrapper.unmount()
      }
    }
  )
  it.each([true, false])(
    'keeps the creation key when the same untouched draft is sent again, detour=%s',
    async (detour) => {
      vi.spyOn(message, 'error').mockImplementation(vi.fn())
      const service = historyService()
      service.createSession
        .mockReset()
        .mockRejectedValueOnce(new Error('gateway'))
        .mockResolvedValue('first')
      service.getSessionInfo.mockResolvedValue({
        data: { session_id: 'other', messages: pair(1, 'other') }
      })
      const wrapper = mountConversation(service)
      try {
        await send(wrapper, 'original')
        if (detour) {
          await load(wrapper, 'other')
          await wrapper.get('[data-testid="new-chat"]').trigger('click')
          await flushPromises()
        }
        expect(wrapper.get('textarea').element.value).toBe('original')
        expect(rows(wrapper)).toHaveLength(1)
        expect(rows(wrapper)[0].content).toContain('original')
        expect(rows(wrapper)[0].content).toContain(DEFAULT_AI_CHAT_LABELS.noRetryContext)
        await wrapper.get('textarea').trigger('keydown', { key: 'Enter' })
        await flushPromises()
        const keys = service.createSession.mock.calls.map((call) => call[1])
        expect(keys[0]).toBeTruthy()
        expect(keys).toEqual([keys[0], keys[0]])
        expect(service.sendChatMessage).toHaveBeenCalledOnce()
        expect(service.sendChatMessage.mock.calls[0][3]).toBe(keys[0])
      } finally {
        wrapper.unmount()
      }
    }
  )
  it.each([true, false])(
    'a background deletion does not destroy the unrelated draft, second draft=%s',
    async (second) => {
      vi.spyOn(message, 'warning').mockImplementation(vi.fn())
      const service = historyService()
      service.getSessionInfo
        .mockResolvedValueOnce({ data: { session_id: 'first', messages: pair(1, 'old') } })
        .mockRejectedValueOnce(new AIAPIError('RESOURCE_NOT_ACCESSIBLE', 404))
      const wrapper = mountConversation(service)
      try {
        const input = wrapper.get('textarea')
        await input.setValue('draft in new chat')
        await load(wrapper)
        expect(input.element.value).toBe('')
        if (second) await input.setValue('second draft')
        notify()
        await flushPromises()
        expect(input.element.value).toBe(second ? 'second draft' : 'draft in new chat')
        if (second) {
          await clickAction(wrapper, DEFAULT_AI_CHAT_LABELS.newChat)
          expect(input.element.value).toBe('draft in new chat')
          await clickAction(wrapper, DEFAULT_AI_CHAT_LABELS.newChat)
          expect(input.element.value).toBe('second draft')
        }
        expect(service.createSession).not.toHaveBeenCalled()
        await input.trigger('keydown', { key: 'Enter' })
        await flushPromises()
        await wrapper.get('[data-testid="new-chat"]').trigger('click')
        await flushPromises()
        expect(input.element.value).toBe(second ? 'draft in new chat' : '')
      } finally {
        wrapper.unmount()
      }
    }
  )
  it('keeps the original creation retry separate from a draft recovered after deletion', async () => {
    vi.spyOn(message, 'error').mockImplementation(vi.fn())
    vi.spyOn(message, 'warning').mockImplementation(vi.fn())
    const service = historyService()
    service.createSession
      .mockReset()
      .mockRejectedValueOnce(new Error('gateway'))
      .mockResolvedValue('created')
    service.getSessionInfo
      .mockResolvedValueOnce({ data: { session_id: 'first', messages: [] } })
      .mockRejectedValueOnce(new AIAPIError('RESOURCE_NOT_ACCESSIBLE', 404))
    const wrapper = mountConversation(service)
    try {
      const original = { matchContext: { projectRef: 'project-a' } }
      await wrapper.setProps({ collectContext: () => original })
      await send(wrapper, 'first draft')
      await load(wrapper)
      await wrapper.get('textarea').setValue('second draft')
      notify()
      await flushPromises()
      expect(rows(wrapper)).toEqual([])
      expect(wrapper.get('textarea').element.value).toBe('second draft')
      await clickAction(wrapper, DEFAULT_AI_CHAT_LABELS.newChat)
      expect(wrapper.emitted('restore-context')?.at(-1)).toEqual([original])
      expect(wrapper.get('textarea').element.value).toBe('first draft')
      await wrapper.get('.retry-message').trigger('click')
      await flushPromises()
      const key = service.createSession.mock.calls[0][1]
      expect(service.createSession.mock.calls[1][1]).toBe(key)
      expect(service.sendChatMessage.mock.calls[0].slice(0, 4)).toEqual([
        'first draft',
        'created',
        original,
        key
      ])
      await clickAction(wrapper, DEFAULT_AI_CHAT_LABELS.newChat)
      expect(wrapper.get('textarea').element.value).toBe('second draft')
      expect(rows(wrapper)).toEqual([])
    } finally {
      wrapper.unmount()
    }
  })

  it.each(['send', 'switch', 'newer refresh', 'close'])(
    'ignores a late background read after %s',
    async (action) => {
      const service = historyService()
      let finish!: () => void
      const wait = new Promise<void>((resolve) => {
        finish = resolve
      })
      service.getSessionInfo
        .mockImplementationOnce(async () => {
          await wait
          return { data: { session_id: 'first', messages: pair(1, 'stale') } }
        })
        .mockImplementation(async (id: string) => ({
          data: { session_id: id, messages: pair(2, 'updated') }
        }))
      const wrapper = mountConversation(service)
      try {
        await send(wrapper)
        notify()
        await flushPromises()
        const lookup = service.getSessionInfo.mock.calls[0][1] as AbortSignal
        if (action === 'send') {
          service.getSessionInfo.mockResolvedValueOnce({
            data: { session_id: 'first', messages: [...pair(1, 'question'), ...pair(2, 'second')] }
          })
          await send(wrapper, 'second')
          expect(service.sendChatMessage).toHaveBeenCalledTimes(2)
        } else if (action === 'switch') await load(wrapper, 'other')
        else if (action === 'close') await wrapper.setProps({ open: false })
        else notify()
        await flushPromises()
        expect(lookup.aborted).toBe(true)
        finish()
        await flushPromises()
        const questions = rows(wrapper)
          .filter((row) => row.role === 'user')
          .map((row) => row.content)
        expect(questions).toEqual(
          action === 'send'
            ? ['question', 'second']
            : action === 'close'
              ? ['question']
              : ['updated']
        )
      } finally {
        finish()
        wrapper.unmount()
      }
    }
  )

  it('allows continued typing during a background history refresh', async () => {
    const service = historyService()
    let release!: () => void
    const wait = new Promise<void>((done) => {
      release = done
    })
    service.getSessionInfo.mockImplementation(async () => {
      await wait
      return { data: { session_id: 'first', messages: pair(1, 'question') } }
    })
    const wrapper = mountConversation(service)
    try {
      await send(wrapper)
      await wrapper.get('textarea').setValue('in progress')
      notify()
      await flushPromises()
      expect(service.getSessionInfo).toHaveBeenCalledOnce()
      const field = wrapper.get('textarea')
      expect(field.element.disabled).toBe(false)
      await field.setValue('in progress during refresh')
      release()
      await flushPromises()
      expect(field.element.value).toBe('in progress during refresh')
    } finally {
      release()
      await flushPromises()
      wrapper.unmount()
    }
  })
  it.each([true, false])(
    'does not repeat an unconfirmed question when earlier answers are local, local=%s',
    async (local) => {
      vi.spyOn(message, 'warning').mockImplementation(vi.fn())
      const service = historyService()
      service.sendChatMessage
        .mockResolvedValueOnce({
          userMessageId: '1-user',
          stream: createMessageStream(
            'answer 1',
            local ? { degraded: true, degradation_reason: 'PERSISTENCE_UNAVAILABLE' } : undefined
          )
        })
        .mockRejectedValueOnce(new Error('gateway'))
      const stored = [...(local ? [] : pair(1, 'one')), ...pair(2, 'two')]
      service.getSessionInfo.mockResolvedValueOnce({
        data: { session_id: 'first', messages: stored }
      })
      const wrapper = mountConversation(service)
      try {
        await send(wrapper, 'one')
        await send(wrapper, 'two')
        notify()
        await flushPromises()
        expect(
          rows(wrapper)
            .filter((r) => r.role === 'user')
            .map((r) => r.content)
        ).toEqual(['one', 'two'])
        expect(rows(wrapper).at(-1)?.content).toContain('two')
        service.sendChatMessage.mockResolvedValueOnce({
          userMessageId: '2-user',
          stream: createMessageStream('answer 2')
        })
        service.getSessionInfo.mockRejectedValueOnce(new Error('offline'))
        await wrapper.get('.retry-message').trigger('click')
        await flushPromises()
        expect(rows(wrapper).map(({ content }) => content)).toEqual([
          'one',
          'answer 1',
          'two',
          'answer 2'
        ])
      } finally {
        wrapper.unmount()
      }
    }
  )
})
