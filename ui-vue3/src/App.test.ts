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
import { createPinia } from 'pinia'
import { useMeshStore } from './stores/mesh'
import { PROVIDE_INJECT_KEY } from './base/enums/ProvideInject'
import { i18n, localeConfig } from './base/i18n'
import { defineComponent, ref } from 'vue'
import ConsoleLayout from './layout/index.vue'
import LayoutHeader from './layout/header/layout_header.vue'
import * as search from './api/service/globalSearch'
import App from './App.vue'
import {
  AUTH_CHANGE_KEY,
  authenticatedSubject,
  removeAuthState,
  updateAuthState
} from './utils/AuthUtil'
import { syncAuthenticatedPrincipal } from './auth/session'
import * as login from './api/service/login'

vi.mock('./layout/menu/layout_menu.vue', () => ({ default: { template: '<div />' } }))
vi.mock('./layout/breadcrumb/layout_bread.vue', () => ({ default: { template: '<div />' } }))

afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
  removeAuthState()
})

const RuleEditor = defineComponent({
  setup() {
    // Like the YAML editor, read once at mount and keep a local editable draft.
    const draft = ref(authenticatedSubject.value + '/' + useMeshStore().mesh)
    return { draft }
  },
  template: '<input class="rule-editor" v-model="draft" />'
})

async function mountConsole(withHeader = false, withEditor = false) {
  const page = withHeader ? LayoutHeader : { template: '<main />' }
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      withEditor
        ? {
            path: '/',
            component: ConsoleLayout,
            children: [{ path: '', name: 'Home', component: RuleEditor }]
          }
        : { path: '/', name: 'Home', component: page },
      { path: '/login', name: 'Login', component: page }
    ]
  })
  await router.push('/')
  const wrapper = mount(App, {
    attachTo: document.body,
    global: {
      plugins: [router, createPinia(), i18n],
      provide: {
        [PROVIDE_INJECT_KEY.LOCALE]: localeConfig,
        [PROVIDE_INJECT_KEY.COLLAPSED]: false,
        [PROVIDE_INJECT_KEY.LAYOUT_ROUTE_KEY]: vi.fn()
      },
      stubs: {
        'a-layout': { template: '<div><slot /></div>' },
        'a-layout-content': { template: '<div><slot /></div>' },
        'a-layout-footer': true,
        'a-layout-sider': true,
        'a-layout-header': { template: '<header><slot /></header>' },
        'a-flex': { template: '<div><slot /></div>' },
        'a-form': true,
        'a-form-item': true,
        'a-select': true,
        'a-select-option': true,
        'a-input-group': true,
        'a-auto-complete': true,
        'a-button': true,
        'a-popover': true,
        'a-avatar': true,
        'a-menu': true,
        'a-menu-item': true,
        'a-dropdown': true,
        'a-segmented': true,
        'color-picker': true,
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

it('ignores a stale identity check after logout and discards private state on 401', async () => {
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
  getUser.mockRejectedValueOnce({ response: { status: 401 } })
  document.dispatchEvent(new Event('visibilitychange'))
  await flushPromises()
  expect(wrapper.find('textarea').exists()).toBe(false)
  wrapper.unmount()
})

it('changes the header and chat together and ignores a previous account’s late mesh list', async () => {
  updateAuthState(true, 'alice', 'one')
  let finish!: (value: { data: { id: string }[] }) => void
  const meshes = vi
    .spyOn(search, 'meshesSearch')
    .mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finish = resolve
        })
    )
    .mockResolvedValue({ data: [{ id: 'bob-mesh' }] })
  const getUser = vi.spyOn(login, 'getUserInfo').mockResolvedValue({
    data: { ...user('two').data, username: 'bob' }
  })
  const { wrapper } = await mountConsole(true)
  expect(wrapper.get('.username').text()).toBe('alice')
  const store = useMeshStore()
  store.mesh = 'alice-mesh'
  await wrapper.get('button').trigger('click')
  await wrapper.get('textarea').setValue('private')
  otherTab('check')
  await flushPromises()
  expect(wrapper.get('.username').text()).toBe('bob')
  expect(authenticatedSubject.value).toBe('two')
  expect(wrapper.get('textarea').element.value).toBe('')
  expect(meshes).toHaveBeenCalledTimes(2)
  expect(store.mesh).toBe('bob-mesh')
  finish({ data: [{ id: 'alice-mesh' }] })
  await flushPromises()
  expect(store.mesh).toBe('bob-mesh')
  getUser.mockResolvedValue(user('two'))
  otherTab('check')
  await flushPromises()
  expect(wrapper.get('.username').text()).toBe('admin')
  expect(meshes).toHaveBeenCalledTimes(2)
  wrapper.unmount()
})

it.each(['one', 'two'])(
  'keeps chat masked during an outage until subject %s is verified',
  async (subject) => {
    updateAuthState(true, 'admin', 'one')
    const { wrapper } = await mountConsole()
    await wrapper.get('button').trigger('click')
    await wrapper.get('textarea').setValue('unsent')
    const getUser = vi
      .spyOn(login, 'getUserInfo')
      .mockRejectedValueOnce({ response: { status: 503 } })
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValue(user(subject))
    vi.useFakeTimers()
    otherTab('check')
    await flushPromises()
    expect(wrapper.get('textarea').isVisible()).toBe(false)
    expect(wrapper.findAll('button')).toHaveLength(1)
    await vi.advanceTimersByTimeAsync(1000)
    expect(getUser).toHaveBeenCalledTimes(2)
    expect(wrapper.get('textarea').isVisible()).toBe(false)
    window.dispatchEvent(new Event('online'))
    await flushPromises()
    expect(wrapper.get('textarea').element.value).toBe(subject === 'one' ? 'unsent' : '')
    expect(wrapper.get('textarea').isVisible()).toBe(subject === 'one')
    await vi.advanceTimersByTimeAsync(60000)
    expect(getUser).toHaveBeenCalledTimes(3)
    wrapper.unmount()
  }
)

it.each(['local', 'remote'])(
  'cancels scheduled verification on %s logout and unmount',
  async (source) => {
    updateAuthState(true, 'admin', 'one')
    const { wrapper } = await mountConsole()
    vi.useFakeTimers()
    const getUser = vi.spyOn(login, 'getUserInfo').mockRejectedValue(new Error('offline'))
    otherTab('check')
    await flushPromises()
    if (source === 'local') removeAuthState()
    else otherTab('logout')
    await vi.advanceTimersByTimeAsync(60000)
    expect(wrapper.find('textarea').exists()).toBe(false)
    expect(getUser).toHaveBeenCalledOnce()
    otherTab('login')
    await flushPromises()
    wrapper.unmount()
    await vi.advanceTimersByTimeAsync(60000)
    expect(getUser).toHaveBeenCalledTimes(2)
  }
)

it.each(['alice', 'bob'])(
  'unmounts old editors until the new mesh for %s is verified',
  async (next) => {
    updateAuthState(true, 'alice')
    vi.spyOn(login, 'getUserInfo').mockResolvedValue(user(next))
    let finish!: (value: { data: { id: string }[] }) => void
    const meshes = vi
      .spyOn(search, 'meshesSearch')
      .mockResolvedValueOnce({ data: [{ id: 'B' }] })
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            finish = resolve
          })
      )
    const { wrapper } = await mountConsole(false, true)
    try {
      await flushPromises()
      const editor = () => wrapper.get<HTMLInputElement>('.rule-editor')
      expect(editor().element.value).toBe('alice/B')
      await editor().setValue('old YAML')
      otherTab('check')
      await flushPromises()
      if (next === 'alice') {
        expect(editor().element.value).toBe('old YAML')
        otherTab('logout')
        await flushPromises()
        expect(wrapper.find('.rule-editor').exists()).toBe(false)
        otherTab('login')
        await flushPromises()
      }
      expect(meshes).toHaveBeenCalledTimes(2)
      expect(wrapper.find('.rule-editor').exists()).toBe(false)
      finish({ data: [{ id: 'A' }, { id: 'B' }] })
      await flushPromises()
      expect(editor().element.value).toBe(next + '/A')
    } finally {
      wrapper.unmount()
    }
  }
)

it('does not mount the editor on an empty registry list and lets the user retry', async () => {
  updateAuthState(true, 'alice')
  const meshes = vi
    .spyOn(search, 'meshesSearch')
    .mockResolvedValueOnce({ data: [] })
    .mockResolvedValueOnce({ data: [{ id: 'B' }] })
  const { wrapper } = await mountConsole(false, true)
  try {
    await flushPromises()
    expect(wrapper.find('.rule-editor').exists()).toBe(false)
    await wrapper.get('[data-testid="retry-mesh"]').trigger('click')
    await flushPromises()
    expect(meshes).toHaveBeenCalledTimes(2)
    expect(wrapper.get<HTMLInputElement>('.rule-editor').element.value).toBe('alice/B')
  } finally {
    wrapper.unmount()
  }
})

it('keeps the draft mounted and locked until sign-out succeeds in the other tab', async () => {
  updateAuthState(true, 'admin', 'one')
  const { wrapper, router } = await mountConsole()
  const check = vi.spyOn(login, 'getUserInfo')
  try {
    await wrapper.get('button').trigger('click')
    await wrapper.get('textarea').setValue('private')
    otherTab('logout-pending')
    await flushPromises()
    expect(wrapper.get('textarea').isVisible()).toBe(false)
    otherTab('logout-failed')
    document.dispatchEvent(new Event('visibilitychange'))
    await flushPromises()
    expect(check).not.toHaveBeenCalled()
    expect(wrapper.get('.session-status button').isVisible()).toBe(true)
    expect(wrapper.get('textarea').element.value).toBe('private')
    otherTab('logout')
    await flushPromises()
    expect(wrapper.find('textarea').exists()).toBe(false)
    await wrapper.get('.session-status a').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.name).toBe('Login')
  } finally {
    wrapper.unmount()
  }
})

it('allows retry after a failed logout without falsely broadcasting success', async () => {
  updateAuthState(true, 'admin', 'one')
  const { wrapper, router } = await mountConsole()
  const signOut = vi
    .spyOn(login, 'logout')
    .mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValueOnce({})
  const notify = vi.spyOn(Storage.prototype, 'setItem')
  try {
    otherTab('logout-pending')
    otherTab('logout-failed')
    await flushPromises()
    await wrapper.get('.session-status button').trigger('click')
    await flushPromises()
    expect(authenticatedSubject.value).toBe('one')
    expect(notify).not.toHaveBeenCalledWith(AUTH_CHANGE_KEY, 'logout')
    expect(notify).toHaveBeenCalledWith(AUTH_CHANGE_KEY, 'logout-failed')
    await wrapper.get('.session-status button').trigger('click')
    await flushPromises()
    expect(signOut).toHaveBeenCalledTimes(2)
    expect(notify).toHaveBeenCalledWith(AUTH_CHANGE_KEY, 'logout')
    expect(router.currentRoute.value.name).toBe('Login')
    expect(wrapper.find('textarea').exists()).toBe(false)
  } finally {
    wrapper.unmount()
  }
})
