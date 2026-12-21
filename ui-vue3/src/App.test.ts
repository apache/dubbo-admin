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

import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import App from './App.vue'
import {
  AUTH_CHANGE_KEY,
  authenticatedSubject,
  removeAuthState,
  updateAuthState
} from './utils/AuthUtil'
import { syncAuthenticatedPrincipal } from './auth/session'
import * as login from './api/service/login'

afterEach(() => {
  vi.restoreAllMocks()
  removeAuthState()
})

async function mountConsole() {
  const page = { template: '<main />' }
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', name: 'Home', component: page },
      { path: '/login', name: 'Login', component: page }
    ]
  })
  await router.push('/')
  const wrapper = mount(App, {
    attachTo: document.body,
    global: {
      plugins: [router],
      stubs: {
        'a-config-provider': { template: '<div><slot /></div>' },
        'a-float-button': { template: '<button />' },
        AgentDrawer: {
          props: ['agentDrawerOpen'],
          template: '<textarea v-show="agentDrawerOpen" />'
        }
      }
    }
  })
  return { wrapper, router }
}

it('unmounts private chat state on logout, account changes and the login route', async () => {
  const { wrapper, router } = await mountConsole()
  expect(wrapper.find('textarea').exists()).toBe(false)
  updateAuthState(true, 'admin', 'one')
  await flushPromises()
  await wrapper.find('button').trigger('click')
  expect(wrapper.get('textarea').isVisible()).toBe(true)
  await wrapper.get('textarea').setValue('private')
  updateAuthState(true, 'admin', 'two')
  await flushPromises()
  expect(wrapper.get('textarea').element.value).toBe('')
  expect(wrapper.get('textarea').isVisible()).toBe(false)
  removeAuthState()
  await flushPromises()
  expect(wrapper.find('textarea').exists()).toBe(false)
  updateAuthState(true, 'admin', 'two')
  await router.push('/login')
  await flushPromises()
  expect(wrapper.find('textarea').exists()).toBe(false)
  expect(wrapper.findAll('button')).toHaveLength(1)
  wrapper.unmount()
})

const user = (subject: string) => ({ data: { username: 'admin', subject } as login.Principal })
const otherTab = (newValue: string) =>
  window.dispatchEvent(new StorageEvent('storage', { key: AUTH_CHANGE_KEY, newValue }))

it('announces only login transitions to other tabs without publishing account data', () => {
  const notify = vi.spyOn(Storage.prototype, 'setItem')
  updateAuthState(true, 'admin', 'one')
  updateAuthState(true, 'admin', 'one')
  removeAuthState()
  expect(notify.mock.calls.filter(([key]) => key === AUTH_CHANGE_KEY)).toEqual([
    [AUTH_CHANGE_KEY, 'login'],
    [AUTH_CHANGE_KEY, 'logout']
  ])
  expect(localStorage.getItem(AUTH_CHANGE_KEY)).toBeNull()
})

it('rejects an older route check after the principal is invalidated', async () => {
  updateAuthState(true, 'admin', 'one')
  const getUser = vi.spyOn(login, 'getUserInfo').mockResolvedValue(user('one'))
  const oldRequest = syncAuthenticatedPrincipal()
  removeAuthState()
  updateAuthState(true, 'admin', 'two')
  await expect(oldRequest).rejects.toMatchObject({ name: 'AbortError' })
  expect(authenticatedSubject.value).toBe('two')
  expect(getUser).toHaveBeenCalledOnce()
})

it('drops a signed-out tab immediately and checks the new identity before offering chat', async () => {
  const getUser = vi.spyOn(login, 'getUserInfo').mockResolvedValue(user('two'))
  updateAuthState(true, 'admin', 'one')
  const { wrapper } = await mountConsole()
  await wrapper.get('button').trigger('click')
  const original = wrapper.get('textarea')
  await original.setValue('private')
  otherTab('logout')
  await flushPromises()
  expect(wrapper.find('textarea').exists()).toBe(false)
  expect(getUser).not.toHaveBeenCalled()
  otherTab('login')
  await flushPromises()
  expect(getUser).toHaveBeenCalledOnce()
  expect(wrapper.get('textarea').element).not.toBe(original.element)
  expect(wrapper.get('textarea').element.value).toBe('')
  expect(wrapper.get('textarea').isVisible()).toBe(false)
  wrapper.unmount()
  otherTab('login')
  expect(getUser).toHaveBeenCalledOnce()
})

it('masks private chat on return, preserving a draft only for the same verified subject', async () => {
  let finish!: (value: ReturnType<typeof user>) => void
  const getUser = vi.spyOn(login, 'getUserInfo').mockImplementation(
    () =>
      new Promise((resolve) => {
        finish = resolve
      })
  )
  updateAuthState(true, 'admin', 'one')
  const { wrapper } = await mountConsole()
  await wrapper.get('button').trigger('click')
  await wrapper.get('textarea').setValue('private')
  expect(wrapper.get('textarea').isVisible()).toBe(true)
  document.dispatchEvent(new Event('visibilitychange'))
  await flushPromises()
  expect(getUser).toHaveBeenCalledOnce()
  expect(wrapper.get('textarea').isVisible()).toBe(false)
  finish(user('one'))
  await flushPromises()
  expect(wrapper.get('textarea').element.value).toBe('private')
  expect(wrapper.get('textarea').isVisible()).toBe(true)
  // Opening another tab with an existing session should request verification, not discard drafts.
  otherTab('check')
  await flushPromises()
  finish(user('one'))
  await flushPromises()
  expect(wrapper.get('textarea').element.value).toBe('private')
  window.dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true }))
  await flushPromises()
  expect(getUser).toHaveBeenCalledTimes(3)
  finish(user('two'))
  await flushPromises()
  expect(wrapper.get('textarea').element.value).toBe('')
  expect(wrapper.get('textarea').isVisible()).toBe(false)
  wrapper.unmount()
})

it('ignores a stale identity check that completes after a logout and fails closed on errors', async () => {
  let finish!: (value: ReturnType<typeof user>) => void
  const getUser = vi.spyOn(login, 'getUserInfo').mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        finish = resolve
      })
  )
  updateAuthState(true, 'admin', 'one')
  const { wrapper } = await mountConsole()
  document.dispatchEvent(new Event('visibilitychange'))
  await flushPromises()
  otherTab('logout')
  finish(user('one'))
  await flushPromises()
  expect(wrapper.find('textarea').exists()).toBe(false)
  updateAuthState(true, 'admin', 'two')
  await flushPromises()
  getUser.mockRejectedValueOnce(new Error('offline'))
  document.dispatchEvent(new Event('visibilitychange'))
  await flushPromises()
  expect(wrapper.find('textarea').exists()).toBe(false)
  wrapper.unmount()
})
