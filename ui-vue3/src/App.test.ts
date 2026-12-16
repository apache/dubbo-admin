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
import { afterEach, expect, it } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import App from './App.vue'
import { removeAuthState, updateAuthState } from './utils/AuthUtil'

afterEach(removeAuthState)

it('unmounts private chat state on logout, account changes and the login route', async () => {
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
