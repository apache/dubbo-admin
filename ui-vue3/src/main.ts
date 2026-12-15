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
import { createApp } from 'vue'
import Antd from 'ant-design-vue'
import '@/assets/iconfont/iconfont.css'
import router from './router'
import App from './App.vue'
import 'ant-design-vue/dist/reset.css'
import { i18n } from '@/base/i18n'

import Vue3ColorPicker from 'vue3-colorpicker'

import 'vue3-colorpicker/style.css'
import 'nprogress/nprogress.css'
import piniaPluginPersistedstate from 'pinia-plugin-persistedstate'

import { updateAuthState } from '@/utils/AuthUtil'
import { createPinia } from 'pinia'
import { loadAuthConfiguration, syncAuthenticatedPrincipal } from '@/auth/session'

const MOCK_RELOAD_FLAG = '__msw_mock_reload__'

/**
 * `worker.start()` resolves once the Service Worker is registered and
 * activated, which does not mean it already controls this client. Until the
 * takeover happens every request bypasses MSW and reaches the real backend
 * through the Vite dev proxy, so the first request fired by the router guard
 * fails whenever no backend is listening.
 *
 * Returns whether bootstrap may continue. On a cold load the worker cannot
 * claim the page before the initial requests are dispatched, so the page is
 * reloaded once; the sessionStorage flag keeps that from looping.
 */
async function waitForMockWorkerControl(): Promise<boolean> {
  if (navigator.serviceWorker.controller) {
    sessionStorage.removeItem(MOCK_RELOAD_FLAG)
    return true
  }

  if (!sessionStorage.getItem(MOCK_RELOAD_FLAG)) {
    sessionStorage.setItem(MOCK_RELOAD_FLAG, '1')
    console.warn('[Mock Mode] MSW worker not controlling the page; reloading once')
    location.reload()
    return false
  }

  await new Promise<void>((resolve) => {
    const timer = window.setTimeout(() => {
      console.warn(
        '[Mock Mode] MSW worker did not take control within 3000ms; continuing bootstrap'
      )
      resolve()
    }, 3000)
    navigator.serviceWorker.addEventListener(
      'controllerchange',
      () => {
        window.clearTimeout(timer)
        resolve()
      },
      { once: true }
    )
  })
  sessionStorage.removeItem(MOCK_RELOAD_FLAG)
  return true
}

async function bootstrap() {
  if (import.meta.env.VITE_MOCK_ENABLED === 'true') {
    const { worker, workerStartOptions } = await import('./mocks/browser')
    await worker.start(workerStartOptions)
    if (!(await waitForMockWorkerControl())) return

    updateAuthState(true, 'admin')
    console.info('[Mock Mode] MSW enabled, auto-logged in as admin')
  }

  const app = createApp(App)

  const pinia = createPinia()

  pinia.use(piniaPluginPersistedstate)

  router.beforeEach(async (to) => {
    await loadAuthConfiguration()
    if (to.path.startsWith('/login')) return true
    try {
      await syncAuthenticatedPrincipal()
      return true
    } catch {
      return { path: '/login', query: { redirect: to.fullPath } }
    }
  })

  app.use(Antd).use(Vue3ColorPicker).use(pinia).use(i18n).use(router).mount('#app')
}

bootstrap()
