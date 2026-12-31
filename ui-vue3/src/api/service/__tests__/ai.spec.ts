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

import { afterEach, describe, expect, it, vi } from 'vitest'
import { aiService } from '../ai'
import { aiClient } from '../aiTransport'
import type { AIChatRequestContext } from '../aiMemory'

const context: AIChatRequestContext = {
  matchContext: { projectRef: 'project-a', taskType: 'diagnosis' }
}

describe('aiService.sendChatMessage', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('sends explicit matching at the top level accepted by strict chat decoding', async () => {
    const stream = new ReadableStream()
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      body: stream,
      headers: new Headers({ 'X-Chat-Message-ID': '12-user', 'X-Chat-Completed-Turns': '1' })
    })
    vi.stubGlobal('fetch', fetchMock)

    const { signal } = new AbortController()
    expect(
      await aiService.sendChatMessage('hello', 'session-1', context, 'request-1', signal)
    ).toEqual({ stream, userMessageId: '12-user', completedTurns: 1 })
    expect(fetchMock.mock.calls[0][1].signal).toBe(signal)

    const request = fetchMock.mock.calls[0][1] as RequestInit
    // authenticatedFetch normalizes RequestInit.headers into a Headers instance.
    expect(new Headers(request.headers).get('Idempotency-Key')).toBe('request-1')
    expect(JSON.parse(String(request.body))).toEqual({
      message: 'hello',
      sessionID: 'session-1',
      matchContext: context.matchContext
    })
  })

  it('measures the exact UTF-8 body sent on the wire including matching and escaped text', async () => {
    const fetchMock = vi.fn().mockResolvedValue({ ok: true, body: new ReadableStream() })
    vi.stubGlobal('fetch', fetchMock)
    const prefix = '日志\\path\n"'
    const body = JSON.stringify({
      message: prefix,
      sessionID: 'test',
      matchContext: context.matchContext
    })
    const atLimit = prefix + 'a'.repeat(8 * 1024 * 1024 - new TextEncoder().encode(body).length)
    await aiService.sendChatMessage(atLimit, 'test', context, 'exact')
    expect(new TextEncoder().encode(fetchMock.mock.calls[0][1].body).length).toBe(8 * 1024 * 1024)
    await expect(
      aiService.sendChatMessage(atLimit + 'a', 'test', context, 'large')
    ).rejects.toMatchObject({
      status: 413,
      code: 'MESSAGE_TOO_LARGE'
    })
    expect(fetchMock).toHaveBeenCalledOnce()
  })

  it('omits matching when nothing is selected', async () => {
    const fetchMock = vi.fn().mockResolvedValue({ ok: true, body: new ReadableStream() })
    vi.stubGlobal('fetch', fetchMock)

    await aiService.sendChatMessage('hello', 'session-1', undefined, 'request-2')

    const request = fetchMock.mock.calls[0][1] as RequestInit
    expect(JSON.parse(String(request.body))).toEqual({
      message: 'hello',
      sessionID: 'session-1'
    })
  })

  it('rejects successful responses without a stream body', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, body: null }))

    await expect(
      aiService.sendChatMessage('hello', 'session-1', undefined, 'request-3')
    ).rejects.toThrow('AI service returned an empty response body')
  })

  it('requires the caller to own the logical request key', async () => {
    await expect(aiService.sendChatMessage('hello', 'session-1')).rejects.toThrow(
      'An idempotency key is required'
    )
  })
})

it('passes the logical key and abort signal on session creation', async () => {
  const post = vi
    .spyOn(aiClient, 'post')
    .mockResolvedValue({ data: { data: { session_id: 'created' } } })
  const { signal } = new AbortController()
  try {
    await expect(aiService.createSession(signal, 'first-attempt')).resolves.toBe('created')
    expect(post).toHaveBeenCalledWith('/sessions', undefined, {
      signal,
      headers: { 'Idempotency-Key': 'first-attempt' }
    })
  } finally {
    post.mockRestore()
  }
})
