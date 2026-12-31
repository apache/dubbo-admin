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

import { onMounted, onUnmounted, watch } from 'vue'
import { useRoute } from 'vue-router'
import { getUserInfo } from '@/api/service/login'
import {
  AUTH_CHANGE_KEY,
  authenticatedSubject,
  identityPending,
  logoutState,
  invalidatePrincipal,
  principalSignal,
  setVerifiedPrincipal
} from '@/utils/AuthUtil'
import { accessTokenManager } from './accessToken'

export function useChatIdentity() {
  const route = useRoute()
  const checking = identityPending
  checking.value = document.hidden
  let logoutTimeout: ReturnType<typeof setTimeout> | undefined
  let revision = 0
  let retry: ReturnType<typeof setTimeout> | undefined
  let delay = 1000

  function stopRetry() {
    clearTimeout(retry)
    retry = undefined
  }

  // A local logout or a successful route check can supersede a failed check
  // without producing a storage event in this window.
  watch(authenticatedSubject, () => {
    if (retry === undefined) return
    stopRetry()
    delay = 1000
    checking.value = document.hidden
  })

  function online() {
    if (retry !== undefined) void verify()
  }

  function invalidate() {
    revision++
    stopRetry()
    delay = 1000
    invalidatePrincipal()
    accessTokenManager.clear()
    checking.value = false
  }

  // A tab can close while its request is pending. Leave a way to retry.
  watch(
    logoutState,
    (state) => {
      clearTimeout(logoutTimeout)
      if (state !== 'idle') {
        revision++
        stopRetry()
        checking.value = false
      }
      if (state === 'pending') {
        logoutTimeout = setTimeout(() => {
          logoutState.value = 'failed'
        }, 35000)
      }
    },
    { flush: 'sync' }
  )

  async function verify() {
    if (logoutState.value !== 'idle') return
    stopRetry()
    const current = ++revision
    checking.value = true
    if (document.hidden) return
    if (!route.name || route.name === 'Login') {
      checking.value = false
      return
    }
    const signal = principalSignal()
    try {
      const { data } = await getUserInfo()
      if (current !== revision || signal.aborted) return
      if (!data?.username) return invalidate()
      const subject = data.subject || data.username
      if (authenticatedSubject.value !== subject) accessTokenManager.clear()
      setVerifiedPrincipal(data.username, subject)
      delay = 1000
    } catch (error) {
      if (current !== revision || signal.aborted) return
      // The Admin interceptor normally handles 401 and aborts the principal.
      const failure = error as { status?: number; response?: { status?: number } }
      if ((failure?.response?.status ?? failure?.status) === 401) return invalidate()
      // Keep the drawer and its portals hidden until we can verify the owner.
      // Network failures are not evidence of a logout.
      retry = setTimeout(verify, delay)
      delay = Math.min(delay * 2, 30000)
    } finally {
      if (current === revision && retry === undefined) checking.value = false
    }
  }

  function changed(event: StorageEvent) {
    if (event.key !== AUTH_CHANGE_KEY) return
    if (event.newValue === 'logout-pending') logoutState.value = 'pending'
    if (event.newValue === 'logout-failed' && logoutState.value === 'pending')
      logoutState.value = 'failed'
    if (event.newValue === 'logout' || event.newValue === 'login') {
      logoutState.value = 'idle'
      invalidate()
    }
    if (event.newValue === 'login' || event.newValue === 'check') void verify()
  }

  function restored(event: PageTransitionEvent) {
    if (event.persisted) void verify()
  }

  onMounted(() => {
    window.addEventListener('online', online)
    window.addEventListener('storage', changed)
    window.addEventListener('pageshow', restored)
    document.addEventListener('visibilitychange', verify)
  })
  onUnmounted(() => {
    clearTimeout(logoutTimeout)
    checking.value = false
    revision++
    stopRetry()
    window.removeEventListener('online', online)
    window.removeEventListener('storage', changed)
    window.removeEventListener('pageshow', restored)
    document.removeEventListener('visibilitychange', verify)
  })

  return checking
}
