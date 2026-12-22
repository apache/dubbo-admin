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

import {
  getAuthProviders,
  logout,
  getUserInfo,
  type AuthConfiguration,
  type Principal
} from '@/api/service/login'
import { accessTokenManager } from './accessToken'
import { useRoute, useRouter } from 'vue-router'
import {
  announceLogout,
  logoutState,
  principalSignal,
  removeAuthState,
  updateAuthState
} from '@/utils/AuthUtil'

let configurationPromise: Promise<AuthConfiguration> | undefined

export function providerLoginURL(providerID: string): string {
  return `/api/v1/auth/providers/${encodeURIComponent(providerID)}/login`
}

export async function loadAuthConfiguration(force = false): Promise<AuthConfiguration> {
  if (!configurationPromise || force) {
    configurationPromise = getAuthProviders()
      .then(({ data }) => {
        accessTokenManager.setEnabled(Boolean(data.accessTokenEnabled))
        return data
      })
      .catch((error) => {
        configurationPromise = undefined
        throw error
      })
  }
  return configurationPromise
}

export async function syncAuthenticatedPrincipal(): Promise<Principal> {
  const signal = principalSignal()
  const { data } = await getUserInfo()
  // A response started before logout must never restore the old principal.
  signal.throwIfAborted()
  updateAuthState(true, data.username, data.subject || data.username)
  return data
}

export function useLogout() {
  const router = useRouter()
  const route = useRoute()
  return async () => {
    if (logoutState.value === 'pending') return
    const signal = principalSignal()
    announceLogout('pending')
    try {
      await logout()
    } catch {
      if (!signal.aborted) announceLogout('failed')
      return
    }
    if (signal.aborted) return
    removeAuthState()
    await router.replace({ path: '/login', query: { redirect: route.fullPath } })
  }
}
