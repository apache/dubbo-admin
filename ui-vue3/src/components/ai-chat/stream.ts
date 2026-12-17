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

export interface TokenUsage {
  inputTokens?: number
  outputTokens?: number
  totalTokens?: number
}

interface ChatEvent {
  type: string
  delta?: { type?: string; text?: string }
  usage?: TokenUsage
  final?: { usage?: TokenUsage; degradation_reason?: string }
  error?: { message?: string }
  message?: string
}

export class InvalidChatStream extends Error {}

// A read can end anywhere, including inside a UTF-8 character or between
// the event and data lines. Only dispatch after a complete SSE frame.
export async function* readChatEvents(
  stream: ReadableStream<Uint8Array>,
  signal: AbortSignal
): AsyncGenerator<ChatEvent> {
  const reader = stream.getReader()
  const cancel = () => {
    void reader.cancel().catch(() => {})
  }
  signal.addEventListener('abort', cancel, { once: true })
  const decoder = new TextDecoder()
  let buffer = ''
  let event = ''
  let data: string[] = []
  let ended = false
  try {
    while (!signal.aborted) {
      const { done, value } = await reader.read()
      if (signal.aborted) return
      if (done) {
        ended = true
        throw new InvalidChatStream()
      }
      buffer += decoder.decode(value, { stream: true })
      const lines = buffer.split('\n')
      buffer = lines.pop() || ''
      for (const raw of lines) {
        const line = raw.endsWith('\r') ? raw.slice(0, -1) : raw
        if (line !== '') {
          const colon = line.indexOf(':')
          if (colon < 1) continue
          const field = line.slice(0, colon)
          const text = line.slice(colon + 1).replace(/^ /, '')
          if (field === 'event') event = text
          if (field === 'data') data.push(text)
          continue
        }
        if (!data.length) {
          event = ''
          continue
        }
        let payload: ChatEvent
        try {
          payload = JSON.parse(data.join('\n'))
        } catch {
          throw new InvalidChatStream()
        }
        if (!payload || typeof payload !== 'object' || Array.isArray(payload)) {
          throw new InvalidChatStream()
        }
        const type = event || payload.type
        event = ''
        data = []
        yield { ...payload, type }
        if (type === 'message_stop' || type === 'error') return
      }
    }
  } finally {
    signal.removeEventListener('abort', cancel)
    if (!ended && !signal.aborted) cancel()
    reader.releaseLock()
  }
}
