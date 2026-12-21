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

import { onMounted, onUnmounted, ref } from 'vue'
import { useRoute } from 'vue-router'
import { getUserInfo } from '@/api/service/login'
import {
  AUTH_CHANGE_KEY,
  authenticatedSubject,
  invalidatePrincipal,
  principalSignal
} from '@/utils/AuthUtil'
import { accessTokenManager } from './accessToken'

export function useChatIdentity() {
  const route = useRoute()
  const checking = ref(document.hidden)
  let revision = 0

  function invalidate() {
    revision++
    invalidatePrincipal()
    accessTokenManager.clear()
    checking.value = false
  }

  async function verify() {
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
      const subject = data.subject || data.username
      if (authenticatedSubject.value !== subject) {
        if (authenticatedSubject.value) invalidate()
        authenticatedSubject.value = subject
      }
    } catch {
      if (current === revision && !signal.aborted) invalidate()
    } finally {
      if (current === revision) checking.value = false
    }
  }

  function changed(event: StorageEvent) {
    if (event.key !== AUTH_CHANGE_KEY) return
    if (event.newValue === 'logout' || event.newValue === 'login') invalidate()
    if (event.newValue === 'login' || event.newValue === 'check') void verify()
  }

  function restored(event: PageTransitionEvent) {
    if (event.persisted) void verify()
  }

  onMounted(() => {
    window.addEventListener('storage', changed)
    window.addEventListener('pageshow', restored)
    document.addEventListener('visibilitychange', verify)
  })
  onUnmounted(() => {
    revision++
    window.removeEventListener('storage', changed)
    window.removeEventListener('pageshow', restored)
    document.removeEventListener('visibilitychange', verify)
  })

  return checking
}
