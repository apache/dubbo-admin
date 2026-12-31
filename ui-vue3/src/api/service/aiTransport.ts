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

import axios, { type InternalAxiosRequestConfig } from 'axios'
import { AccessTokenManager, accessTokenManager } from '@/auth/accessToken'

export class AIAPIError extends Error {
  constructor(
    public code: string,
    public status: number
  ) {
    super(code)
  }
}

type RetryConfig = InternalAxiosRequestConfig & { _aiAuthRetried?: boolean }

// Admin issues an HttpOnly AI cookie bound to the login session. Keep one
// transport so chat, Memory and future endpoints share cookie renewal and the
// same-origin request header required for mutations.
const BASE_URL = '/api/v1'

export const aiClient = axios.create({
  baseURL: `${BASE_URL}/ai`,
  timeout: 30000,
  headers: { 'X-AI-Cookie': '1' }
})

aiClient.interceptors.response.use(undefined, async (error) => {
  const config = error.config as RetryConfig | undefined
  const challenge = error.response?.headers?.['www-authenticate']
  if (
    accessTokenManager.isEnabled() &&
    error.response?.status === 401 &&
    typeof challenge === 'string' &&
    challenge.toLowerCase().includes('bearer') &&
    config &&
    !config._aiAuthRetried
  ) {
    config._aiAuthRetried = true
    const { signal } = config
    if (signal?.aborted) throw new axios.CanceledError()
    await waitForRefresh(accessTokenManager, signal instanceof AbortSignal ? signal : undefined)
    if (signal?.aborted) throw new axios.CanceledError()
    return aiClient.request(config)
  }
  return Promise.reject(error)
})

// Cancel just this caller's wait. Other requests may still need the same refresh.
async function waitForRefresh(manager: AccessTokenManager, signal?: AbortSignal | null) {
  if (!signal) return manager.refresh()
  signal.throwIfAborted()
  let onAbort: () => void
  const canceled = new Promise<never>((_, reject) => {
    onAbort = () => reject(signal.reason)
    signal.addEventListener('abort', onAbort, { once: true })
  })
  try {
    await Promise.race([manager.refresh(), canceled])
  } finally {
    signal.removeEventListener('abort', onAbort!)
  }
}

export async function authenticatedFetch(
  input: RequestInfo | URL,
  init: RequestInit = {},
  manager: AccessTokenManager = accessTokenManager,
  fetcher: typeof fetch = fetch
): Promise<Response> {
  const headers = new Headers(init.headers)
  headers.set('X-AI-Cookie', '1')
  const options: RequestInit = { ...init, headers, credentials: 'same-origin', mode: 'same-origin' }
  options.signal?.throwIfAborted()
  const response = await fetcher(input, options)
  if (
    manager.isEnabled() &&
    response.status === 401 &&
    response.headers.get('WWW-Authenticate')?.toLowerCase().includes('bearer')
  ) {
    await waitForRefresh(manager, options.signal)
    options.signal?.throwIfAborted()
    return fetcher(input, options)
  }
  return response
}
