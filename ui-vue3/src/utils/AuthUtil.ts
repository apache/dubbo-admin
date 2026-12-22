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

import Cookies from 'js-cookie'
import { computed, shallowRef } from 'vue'

// Only a server-verified subject owns private state in this tab.
const principal = shallowRef<{ subject: string; username: string }>()
export const authenticatedSubject = computed(() => principal.value?.subject ?? '')
export const authenticatedUsername = computed(() => principal.value?.username ?? '')
export const AUTH_CHANGE_KEY = 'dubbo-admin:auth-change'
export const identityPending = shallowRef(false)
export const logoutState = shallowRef<'idle' | 'pending' | 'failed'>('idle')

export function announceLogout(state: 'pending' | 'failed') {
  logoutState.value = state
  notifyTabs(state === 'pending' ? 'logout-pending' : 'logout-failed')
}

let lifetime = new AbortController()

export function principalSignal() {
  return lifetime.signal
}

// A storage event is an invalidation hint, never proof of identity. Do not
// share a subject, credentials or conversation data between tabs.
function notifyTabs(event: 'login' | 'logout' | 'check' | 'logout-pending' | 'logout-failed') {
  try {
    localStorage.setItem(AUTH_CHANGE_KEY, event)
    localStorage.removeItem(AUTH_CHANGE_KEY)
  } catch {
    // With storage disabled the visibility/pageshow checks still run.
  }
}

export function invalidatePrincipal() {
  lifetime.abort()
  lifetime = new AbortController()
  principal.value = undefined
}

// A verification triggered by another tab must not broadcast a new login.
export function setVerifiedPrincipal(username: string, subject: string) {
  if (authenticatedSubject.value && authenticatedSubject.value !== subject) invalidatePrincipal()
  principal.value = { username, subject }
}

export function updateAuthState(state: boolean, username: string, subject = username) {
  if (!state) return removeAuthState()
  const previous = authenticatedSubject.value
  const existing = Cookies.get('auth-state')
  setVerifiedPrincipal(username, subject)
  Cookies.set('auth-state', JSON.stringify({ state, userinfo: { username } }))
  if (previous !== subject) notifyTabs(previous || !existing ? 'login' : 'check')
}

export function getAuthState() {
  return JSON.parse(Cookies.get('auth-state') || '{}')
}

export function removeAuthState() {
  logoutState.value = 'idle'
  const signedIn = authenticatedSubject.value || Cookies.get('auth-state')
  invalidatePrincipal()
  Cookies.remove('auth-state')
  if (signedIn) notifyTabs('logout')
}
