/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements.  See the NOTICE file distributed with
 * this work for additional information regarding copyright ownership.
 * The ASF licenses this file to You under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with
 * the License.  You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

import { flushPromises, mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { useRoute } from 'vue-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { i18n, localeConfig } from '@/base/i18n'
import { login } from '@/api/service/login'
import Login from './Login.vue'

const { replace, loadAuthConfiguration, syncAuthenticatedPrincipal } = vi.hoisted(() => ({
  replace: vi.fn(),
  loadAuthConfiguration: vi.fn(),
  syncAuthenticatedPrincipal: vi.fn()
}))

vi.mock('vue-router', async (importOriginal) => {
  const original = await importOriginal<typeof import('vue-router')>()
  return {
    ...original,
    useRouter: () => ({ replace }),
    useRoute: vi.fn(() => ({ query: {} }))
  }
})

vi.mock('@/auth/session', async (importOriginal) => {
  const original = await importOriginal<typeof import('@/auth/session')>()
  return { ...original, loadAuthConfiguration, syncAuthenticatedPrincipal }
})

vi.mock('@/api/service/globalSearch', () => ({ meshesSearch: async () => ({ data: [] }) }))
vi.mock('@/api/service/login', () => ({ login: vi.fn() }))
const { info } = vi.hoisted(() => ({ info: vi.fn() }))
vi.mock('ant-design-vue', () => ({
  notification: { info, close: vi.fn() }
}))

describe('Login', () => {
  const assign = vi.fn()
  function renderLogin() {
    return mount(Login, {
      global: {
        plugins: [createPinia(), i18n],
        stubs: {
          'a-card': { template: '<div><slot /></div>' },
          'a-row': { template: '<div><slot /></div>' },
          'a-form': { template: '<form @submit.prevent="$emit(\'finish\')"><slot /></form>' },
          'a-form-item': { template: '<label><slot /></label>' },
          'a-input': {
            props: ['size'],
            template: '<input @input="$emit(\'update:value\', $event.target.value)" />'
          },
          'a-button': {
            props: ['htmlType'],
            template: '<button :type="htmlType"><slot /></button>'
          }
        }
      }
    })
  }

  beforeEach(() => {
    vi.clearAllMocks()
    localeConfig.locale = i18n.global.locale.value = 'cn'
    loadAuthConfiguration.mockResolvedValue({ methods: ['password'], providers: [] })
    syncAuthenticatedPrincipal.mockRejectedValue(new Error('no session'))
    vi.stubGlobal(
      'window',
      new Proxy(window, {
        get(target, key) {
          return key === 'location' ? { assign } : Reflect.get(target, key)
        }
      })
    )
  })

  afterEach(() => {
    vi.unstubAllGlobals()
    localStorage.clear()
  })

  it('always shows both built-ins and explains setup in the selected language without navigating', async () => {
    const wrapper = renderLogin()
    expect(wrapper.get('.provider-btn').attributes('disabled')).toBeDefined()
    await flushPromises()
    expect(wrapper.find('.password-form').exists()).toBe(true)
    const buttons = wrapper.findAll('.provider-btn')
    expect(buttons.map((b) => b.get('img').attributes('src'))).toEqual([
      '/admin/auth-providers/github.svg',
      '/admin/auth-providers/google.svg'
    ])
    await buttons[0].trigger('click')
    expect(info.mock.calls[0][0].message()).toBe('尚未配置 GitHub 登录')
    await wrapper.get('.locale-pill').trigger('click')
    await buttons[1].trigger('click')
    expect(info.mock.calls[1][0].message()).toBe('Google sign-in is not configured')
    for (const [notice] of info.mock.calls) {
      expect(notice.description()).toContain('dubbo-admin.yaml')
      expect(notice.description()).toContain('console.auth.providers')
    }
    expect(assign).not.toHaveBeenCalled()
  })

  it('matches a configured GitHub entry without changing its ID or replacing its metadata', async () => {
    loadAuthConfiguration.mockResolvedValue({
      methods: ['password'],
      providers: [{ id: 'GitHub', displayName: 'GitHub Enterprise', iconUrl: '/enterprise.svg' }]
    })
    const wrapper = renderLogin()
    await flushPromises()
    const buttons = wrapper.findAll('.provider-btn')
    expect(buttons).toHaveLength(2)
    expect(buttons[0].text()).toBe('GitHub Enterprise')
    expect(buttons[0].get('img').attributes('src')).toBe('/enterprise.svg')
    await buttons[0].trigger('click')
    await buttons[1].trigger('click')
    expect(assign).toHaveBeenCalledTimes(1)
    expect(assign).toHaveBeenCalledWith('/api/v1/auth/providers/GitHub/login')
    expect(info.mock.calls[0][0].message()).toContain('Google')
  })

  it('orders built-ins before custom providers and respects password being disabled', async () => {
    loadAuthConfiguration.mockResolvedValue({
      methods: [],
      providers: [
        { id: 'corp-sso', displayName: 'Company SSO' },
        { id: 'GOOGLE', displayName: 'Google' },
        { id: 'github', displayName: 'GitHub' }
      ]
    })
    const wrapper = renderLogin()
    await flushPromises()
    expect(wrapper.find('.password-form').exists()).toBe(false)
    expect(wrapper.find('.auth-divider').exists()).toBe(false)
    const buttons = wrapper.findAll('.provider-btn')
    expect(buttons.map((b) => b.text())).toEqual(['GitHub', 'Google', 'Company SSO'])
    expect(buttons[1].get('img').attributes('src')).toBe('/admin/auth-providers/google.svg')
    for (const button of buttons) await button.trigger('click')
    expect(assign.mock.calls.map(([url]) => url)).toEqual([
      '/api/v1/auth/providers/github/login',
      '/api/v1/auth/providers/GOOGLE/login',
      '/api/v1/auth/providers/corp-sso/login'
    ])
    expect(info).not.toHaveBeenCalled()
  })

  it('treats null methods and providers as empty lists', async () => {
    loadAuthConfiguration.mockResolvedValue({ methods: null, providers: null })
    const wrapper = renderLogin()
    await flushPromises()
    expect(wrapper.find('.password-form').exists()).toBe(false)
    expect(wrapper.findAll('.provider-status')).toHaveLength(2)
  })

  it('offers a retry instead of reporting a missing configuration after a network failure', async () => {
    loadAuthConfiguration.mockRejectedValueOnce(new Error('offline'))
    const wrapper = renderLogin()
    await flushPromises()
    expect(wrapper.findAll('.provider-btn:disabled')).toHaveLength(2)
    expect(wrapper.find('.provider-status').exists()).toBe(false)
    await wrapper.get('[role="alert"] button').trigger('click')
    await flushPromises()
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
    expect(wrapper.findAll('.provider-status')).toHaveLength(2)
  })

  it('waits for the initial session check before allowing login to the requested page', async () => {
    const redirect = '/resources/applications/list?name=orders'
    vi.mocked(useRoute, { partial: true }).mockReturnValueOnce({ query: { redirect } })
    let rejectSession!: (error: Error) => void
    const pendingSession = new Promise((_, reject) => {
      rejectSession = reject
    })
    syncAuthenticatedPrincipal
      .mockReturnValueOnce(pendingSession)
      .mockResolvedValue({ username: 'alice' })

    const wrapper = renderLogin()
    await flushPromises()
    expect(syncAuthenticatedPrincipal).toHaveBeenCalledTimes(1)
    expect(wrapper.find('.password-form').exists()).toBe(false)
    expect(wrapper.findAll('.provider-btn:disabled')).toHaveLength(2)

    rejectSession(new Error('401 Unauthorized'))
    await flushPromises()
    expect(wrapper.findAll('.provider-btn:enabled')).toHaveLength(2)
    expect(replace).not.toHaveBeenCalled()
    await wrapper.get('[autocomplete="username"]').setValue('alice')
    await wrapper.get('[autocomplete="current-password"]').setValue('example')
    await wrapper.get('.password-form').trigger('submit')
    await flushPromises()
    expect(login).toHaveBeenCalledTimes(1)
    expect(replace).toHaveBeenCalledTimes(1)
    expect(replace).toHaveBeenCalledWith(redirect)
  })

  it('clears the password error when retrying and redirects after userinfo succeeds', async () => {
    const wrapper = renderLogin()
    await flushPromises()
    syncAuthenticatedPrincipal.mockResolvedValue({ username: 'alice' })
    await wrapper.get('[autocomplete="username"]').setValue('alice')
    await wrapper.get('[autocomplete="current-password"]').setValue('example')
    expect(wrapper.get('.login-btn').attributes('type')).toBe('submit')
    vi.mocked(login).mockRejectedValueOnce(new Error('unauthorized'))
    await wrapper.get('.password-form').trigger('submit')
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toContain('登录失败')
    expect(replace).not.toHaveBeenCalled()
    await wrapper.get('.password-form').trigger('submit')
    await flushPromises()
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
    expect(login).toHaveBeenCalledTimes(2)
    expect(vi.mocked(login).mock.calls[0][0].get('user')).toBe('alice')
    expect(vi.mocked(login).mock.calls[0][0].get('password')).toBe('example')
    expect(replace).toHaveBeenCalledWith('/')
  })

  it('synchronizes OAuth callback identity through userinfo before redirecting', async () => {
    syncAuthenticatedPrincipal.mockResolvedValue({ username: 'alice' })
    renderLogin()
    await flushPromises()
    expect(syncAuthenticatedPrincipal).toHaveBeenCalledTimes(1)
    expect(replace).toHaveBeenCalledWith('/')
  })
})
