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

import { aiClient, AIAPIError, authenticatedFetch } from './aiTransport'
import type { AIChatRequestContext } from './aiMemory'
import type { ChatReply, ChatResponse, ChatService, Session } from '@/components/ai-chat/types'
export type { ChatMessage, ChatResponse, Session } from '@/components/ai-chat/types'
export { authenticatedFetch } from './aiTransport'

const BASE_URL = '/api/v1'

// AI 服务接口
export const aiService: ChatService<AIChatRequestContext> = {
  // 创建新会话
  async createSession(signal?: AbortSignal, creationKey?: string): Promise<string> {
    const response = await aiClient.post('/sessions', undefined, {
      signal,
      ...(creationKey ? { headers: { 'Idempotency-Key': creationKey } } : {})
    })
    return response.data.data.session_id
  },

  // 获取会话列表
  async getSessions(signal?: AbortSignal): Promise<Session[]> {
    const response = await aiClient.get('/sessions', { signal })
    return response.data.data.sessions || []
  },

  // 获取特定会话信息
  async getSessionInfo(sessionId: string, signal?: AbortSignal): Promise<ChatResponse> {
    const response = await aiClient.get(`/sessions/${sessionId}`, { signal })
    return response.data
  },

  // 删除会话
  async deleteSession(sessionId: string, signal?: AbortSignal): Promise<void> {
    await aiClient.delete(`/sessions/${sessionId}`, { signal })
  },

  // 发送聊天消息（流式响应）
  async sendChatMessage(
    message: string,
    sessionId?: string,
    context?: AIChatRequestContext,
    idempotencyKey?: string,
    signal?: AbortSignal
  ): Promise<ChatReply> {
    if (!idempotencyKey) {
      throw new Error('An idempotency key is required for chat requests')
    }
    const headers: Record<string, string> = {
      'Content-Type': 'application/json',
      'Idempotency-Key': idempotencyKey
    }

    if (sessionId) {
      headers['X-Session-ID'] = sessionId
    }

    // Go limits the entire encoded JSON body, including escapes and metadata.
    const payload = JSON.stringify({
      message,
      sessionID: sessionId,
      matchContext: context?.matchContext
    })
    if (new TextEncoder().encode(payload).byteLength > 8 * 1024 * 1024) {
      throw new AIAPIError('MESSAGE_TOO_LARGE', 413)
    }
    const response = await authenticatedFetch(`${BASE_URL}/ai/chat/stream`, {
      method: 'POST',
      headers,
      signal,
      body: payload
    })

    if (!response.ok) {
      const body = await response.json().catch(() => ({}))
      throw new AIAPIError(body.code || 'REQUEST_FAILED', response.status)
    }
    if (!response.body) {
      throw new Error('AI service returned an empty response body')
    }

    const userMessageId = response.headers?.get('X-Chat-Message-ID')
    if (!userMessageId) return response.body
    const count = response.headers.get('X-Chat-Completed-Turns')
    return {
      stream: response.body,
      userMessageId,
      completedTurns: count && /^\d+$/.test(count) ? Number(count) : undefined
    }
  }
}

export default aiService
