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

import { AxiosError, type AxiosResponse, type InternalAxiosRequestConfig } from 'axios'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { accessTokenManager } from '@/auth/accessToken'
import { removeAuthState, updateAuthState } from '@/utils/AuthUtil'
import { aiClient } from './aiTransport'
import { aiService } from './ai'
import { aiMemoryService } from './aiMemory'

const originalAdapter = aiClient.defaults.adapter

function respond<T>(
  config: InternalAxiosRequestConfig,
  status: number,
  data: T,
  headers: Record<string, string> = {}
): AxiosResponse<T> {
  return { data, status, statusText: '', headers, config }
}

describe('authenticated AI transport', () => {
  afterEach(() => {
    aiClient.defaults.adapter = originalAdapter
    accessTokenManager.setEnabled(false)
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  })

  it('uses the same cookie transport for session and Memory requests', async () => {
    accessTokenManager.setEnabled(true)
    const seen: string[] = []
    aiClient.defaults.adapter = async (config) => {
      expect(config.headers.Authorization).toBeUndefined()
      seen.push(String(config.headers['X-AI-Cookie']))
      return respond(config, 200, { data: { session_id: 'session-1' } })
    }

    await aiService.createSession()
    await aiMemoryService.options()

    expect(seen).toEqual(['1', '1'])
  })

  it('cancels session requests during renewal without interrupting another caller', async () => {
    accessTokenManager.setEnabled(true)
    let finish!: () => void
    const renewal = new Promise<void>((resolve) => {
      finish = resolve
    })
    const refresh = vi.spyOn(accessTokenManager, 'refresh').mockReturnValue(renewal)
    let renewed = false
    const seen: string[] = []
    aiClient.defaults.adapter = async (config) => {
      seen.push(config.method + ' ' + config.url)
      if (!renewed) {
        const response = respond(config, 401, {}, { 'www-authenticate': 'Bearer' })
        throw new AxiosError('Unauthorized', AxiosError.ERR_BAD_REQUEST, config, null, response)
      }
      return respond(config, 200, { data: { sessions: [] } })
    }

    const drawer = new AbortController()
    const canceled = vi.fn()
    const pending = [
      aiService.createSession(drawer.signal),
      aiService.getSessions!(drawer.signal),
      aiService.getSessionInfo!('old', drawer.signal),
      aiService.deleteSession!('old', drawer.signal)
    ].map((request) => request.catch(canceled))
    const other = aiService.getSessions!()
    try {
      await vi.waitFor(() => expect(refresh).toHaveBeenCalledTimes(5))
      drawer.abort()
      await vi.waitFor(() => expect(canceled).toHaveBeenCalledTimes(4))
    } finally {
      renewed = true
      finish()
    }
    await Promise.all(pending)
    await expect(other).resolves.toEqual([])
    expect(seen).toEqual([
      'post /sessions',
      'get /sessions',
      'get /sessions/old',
      'delete /sessions/old',
      'get /sessions',
      'get /sessions'
    ])
  })

  it('does not retry memory writes under a different principal', async () => {
    accessTokenManager.setEnabled(true)
    updateAuthState(true, 'admin', 'alice')
    let finish!: () => void
    const refresh = vi.spyOn(accessTokenManager, 'refresh').mockReturnValue(
      new Promise<void>((resolve) => {
        finish = resolve
      })
    )
    const seen: string[] = []
    aiClient.defaults.adapter = async (config) => {
      seen.push(config.url!)
      if (seen.length === 1) {
        const response = respond(config, 401, {}, { 'www-authenticate': 'Bearer' })
        throw new AxiosError('Unauthorized', AxiosError.ERR_BAD_REQUEST, config, null, response)
      }
      return respond(config, 200, { data: {} })
    }
    try {
      const pending = aiMemoryService.clear({ generation: 1, state_version: 2, enabled: true })
      await vi.waitFor(() => expect(refresh).toHaveBeenCalledOnce())
      updateAuthState(true, 'admin', 'bob')
      finish()
      await expect(pending).rejects.toBeDefined()
      await aiMemoryService.options()
      expect(seen).toEqual(['/memories/clear', '/memory-options'])
    } finally {
      finish()
      removeAuthState()
    }
  })

  it('renews the cookie once and retries a challenged Memory request', async () => {
    accessTokenManager.setEnabled(true)
    const refresh = vi.spyOn(accessTokenManager, 'refresh').mockResolvedValue(undefined)
    const seen: string[] = []
    aiClient.defaults.adapter = async (config) => {
      seen.push(String(config.headers['X-AI-Cookie']))
      if (seen.length === 1) {
        const response = respond(
          config,
          401,
          { code: 'UNAUTHORIZED' },
          { 'www-authenticate': 'Bearer' }
        )
        // A custom adapter must reject non-2xx responses itself.
        throw new AxiosError('Unauthorized', AxiosError.ERR_BAD_REQUEST, config, null, response)
      }
      return respond(config, 200, { data: { projects: [], task_types: [] } })
    }

    await expect(aiMemoryService.options()).resolves.toEqual({ projects: [], task_types: [] })
    expect(seen).toEqual(['1', '1'])
    expect(refresh).toHaveBeenCalledTimes(1)
  })
})
