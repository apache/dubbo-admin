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
import { nextTick } from 'vue'
import { createI18n } from 'vue-i18n'
import { describe, expect, it } from 'vitest'
import { messages } from '@/base/i18n/messages'
import AgentDrawer from '../../AgentDrawer.vue'
import MessageList from '../MessageList.vue'
import { DEFAULT_AI_CHAT_LABELS } from '../types'

describe('AgentDrawer locale', () => {
  it('renders all chat controls in the console locale and responds to language changes', async () => {
    const i18n = createI18n({ legacy: false, locale: 'cn', messages })
    const wrapper = mount(AgentDrawer, {
      props: { agentDrawerOpen: true },
      global: {
        plugins: [i18n],
        stubs: {
          'a-drawer': { template: '<div><slot /></div>' },
          MemoryMatchSelector: true,
          SessionHistoryModal: true
        }
      }
    })
    const list = wrapper.getComponent(MessageList)
    const history = wrapper.get('[data-testid="chat-history"]')
    const newChat = wrapper.get('[data-testid="new-chat"]')
    expect(history.text()).toBe('对话历史')
    expect(newChat.text()).toBe('新对话')
    expect(list.props('labels')).toMatchObject({
      totalTokens: '总 Tokens',
      retry: '重试',
      loadSessionFailed: '加载会话失败'
    })
    for (const key of Object.keys(DEFAULT_AI_CHAT_LABELS)) {
      expect(messages.cn, key).toHaveProperty(['aiChat', key])
      expect(messages.en, key).toHaveProperty(['aiChat', key])
    }
    i18n.global.locale.value = 'en'
    await nextTick()
    expect(history.text()).toBe('History')
    expect(newChat.text()).toBe('New chat')
    expect(list.props('labels')).toMatchObject({
      totalTokens: 'Total tokens',
      retry: 'Retry',
      loadSessionFailed: 'Failed to load the session'
    })
    wrapper.unmount()
  })
})
