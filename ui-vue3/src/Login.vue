<!--
  ~ Licensed to the Apache Software Foundation (ASF) under one or more
  ~ contributor license agreements.  See the NOTICE file distributed with
  ~ this work for additional information regarding copyright ownership.
  ~ The ASF licenses this file to You under the Apache License, Version 2.0
  ~ (the "License"); you may not use this file except in compliance with
  ~ the License.  You may obtain a copy of the License at
  ~
  ~     http://www.apache.org/licenses/LICENSE-2.0
  ~
  ~ Unless required by applicable law or agreed to in writing, software
  ~ distributed under the License is distributed on an "AS IS" BASIS,
  ~ WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
  ~ See the License for the specific language governing permissions and
  ~ limitations under the License.
-->

<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref } from 'vue'
import { login, type AuthProvider } from '@/api/service/login'
import { useRoute, useRouter } from 'vue-router'
import { notification } from 'ant-design-vue'
import {
  EyeInvisibleOutlined,
  EyeOutlined,
  GlobalOutlined,
  LockOutlined,
  UserOutlined
} from '@ant-design/icons-vue'
import { changeLanguage, i18n, localeConfig } from '@/base/i18n'
import { resolveActiveMesh, useMeshStore } from '@/stores/mesh'
import { meshesSearch } from '@/api/service/globalSearch'
import { loadAuthConfiguration, providerLoginURL, syncAuthenticatedPrincipal } from '@/auth/session'
import logo from '@/assets/logo.png'

defineOptions({ name: 'AdminLogin' })

type LoginProvider = AuthProvider & { configured: boolean }

const builtinProviders: AuthProvider[] = [
  {
    id: 'github',
    displayName: 'GitHub',
    iconUrl: '/admin/auth-providers/github.svg'
  },
  {
    id: 'google',
    displayName: 'Google',
    iconUrl: '/admin/auth-providers/google.svg'
  }
]

const userinfo = reactive({ username: '', password: '' })
const methods = ref<string[]>([])
const configuredProviders = ref<AuthProvider[]>([])
const providers = computed<LoginProvider[]>(() => {
  // Only match built-ins case-insensitively. Provider routes use the original ID.
  const remaining = [...configuredProviders.value]
  const builtins = builtinProviders.map((builtin) => {
    const index = remaining.findIndex((p) => p.id.toLowerCase() === builtin.id)
    if (index === -1) return { ...builtin, configured: false }
    const [provider] = remaining.splice(index, 1)
    return { ...provider, iconUrl: provider.iconUrl || builtin.iconUrl, configured: true }
  })
  return [...builtins, ...remaining.map((provider) => ({ ...provider, configured: true }))]
})
const initializing = ref(true)
const configurationFailed = ref(false)
const setupNoticeKey = 'login-provider-setup'
const submitting = ref(false)
const loginFailed = ref(false)
const showPassword = ref(false)
const locale = ref(localeConfig.locale)
const passwordEnabled = computed(() => !initializing.value && methods.value.includes('password'))
const router = useRouter()
const route = useRoute()
const redirect = typeof route.query.redirect === 'string' ? route.query.redirect : '/'
const meshStore = useMeshStore()

function setLocale(val: string) {
  if (locale.value === val) return
  locale.value = val
  localeConfig.locale = val
  changeLanguage(val)
}

async function loadOptions() {
  initializing.value = true
  configurationFailed.value = false
  try {
    const configuration = await loadAuthConfiguration()
    methods.value = configuration.methods ?? []
    configuredProviders.value = configuration.providers ?? []

    // A late 401 from this check would clear a newly established session.
    try {
      await syncAuthenticatedPrincipal()
      await router.replace(redirect)
    } catch {
      // No active Admin session: remain on the login page.
    }
  } catch {
    configurationFailed.value = true
  } finally {
    initializing.value = false
  }
}

onMounted(loadOptions)
onUnmounted(() => notification.close(setupNoticeKey))

async function loginHandle() {
  if (submitting.value) return
  loginFailed.value = false
  submitting.value = true
  const formData = new FormData()
  formData.append('user', userinfo.username)
  formData.append('password', userinfo.password)
  try {
    await login(formData)
    await syncAuthenticatedPrincipal()
    const { data } = await meshesSearch()
    const resolvedMesh = resolveActiveMesh(meshStore.mesh, data)
    if (resolvedMesh !== meshStore.mesh) {
      meshStore.mesh = resolvedMesh
    }
    await router.replace(redirect)
  } catch {
    loginFailed.value = true
  } finally {
    submitting.value = false
  }
}

function providerLogin(provider: LoginProvider) {
  if (!provider.configured) {
    notification.info({
      key: setupNoticeKey,
      message: () =>
        i18n.global.t('loginDomain.providerNotConfiguredTitle', {
          provider: provider.displayName
        }),
      description: () =>
        i18n.global.t('loginDomain.providerNotConfiguredDescription', {
          provider: provider.displayName
        }),
      placement: 'topRight',
      duration: 8
    })
    return
  }
  window.location.assign(providerLoginURL(provider.id))
}
</script>

<template>
  <div class="login-shell">
    <div class="login-topbar">
      <div class="locale-switcher" role="group" :aria-label="$t('accountMenu.language')">
        <button
          v-for="opt in localeConfig.opts"
          :key="opt.value"
          type="button"
          class="locale-pill"
          :class="{ active: locale === opt.value }"
          :aria-pressed="locale === opt.value"
          @click="setLocale(opt.value)"
        >
          {{ opt.title }}
        </button>
      </div>
    </div>

    <div class="login-stage">
      <a-card class="login-card" :bordered="false" :aria-busy="initializing">
        <div class="brand-header">
          <div class="brand-mark">
            <img :src="logo" alt="" />
          </div>
          <div>
            <h1 class="brand-title">{{ $t('loginDomain.title') }}</h1>
            <p class="brand-subtitle">{{ $t('loginDomain.subtitle') }}</p>
          </div>
        </div>

        <div v-if="configurationFailed" class="login-error" role="alert">
          {{ $t('loginDomain.configurationFailed') }}
          <a-button type="link" @click="loadOptions">{{ $t('loginDomain.retry') }}</a-button>
        </div>
        <a-row v-if="passwordEnabled" class="password-method">
          <a-form
            class="password-form"
            layout="vertical"
            :model="userinfo"
            ref="login-form-ref"
            @finish="loginHandle"
          >
            <a-form-item
              class="item"
              :label="$t('loginDomain.username')"
              name="username"
              :rules="[{ required: true }]"
            >
              <a-input
                v-model:value="userinfo.username"
                size="large"
                autocomplete="username"
                :placeholder="$t('loginDomain.username')"
              >
                <template #prefix>
                  <UserOutlined class="input-icon" />
                </template>
              </a-input>
            </a-form-item>
            <a-form-item
              class="item"
              :label="$t('loginDomain.password')"
              name="password"
              :rules="[{ required: true }]"
            >
              <a-input
                :type="showPassword ? 'text' : 'password'"
                v-model:value="userinfo.password"
                size="large"
                autocomplete="current-password"
                :placeholder="$t('loginDomain.password')"
              >
                <template #prefix>
                  <LockOutlined class="input-icon" />
                </template>
                <template #suffix>
                  <button
                    type="button"
                    class="pw-toggle"
                    :aria-label="
                      showPassword ? $t('loginDomain.hidePassword') : $t('loginDomain.showPassword')
                    "
                    @click="showPassword = !showPassword"
                  >
                    <EyeOutlined v-if="showPassword" />
                    <EyeInvisibleOutlined v-else />
                  </button>
                </template>
              </a-input>
            </a-form-item>
            <p v-if="loginFailed" role="alert" class="login-error">
              {{ $t('loginDomain.authFail') }}
            </p>
            <a-form-item class="item submit-item">
              <a-button
                html-type="submit"
                :loading="submitting"
                size="large"
                type="primary"
                class="login-btn"
              >
                {{ $t('loginDomain.login') }}
              </a-button>
            </a-form-item>
          </a-form>
        </a-row>

        <div v-if="passwordEnabled" class="auth-divider">
          <span>{{ $t('loginDomain.orContinueWith') }}</span>
        </div>

        <div class="provider-list">
          <a-button
            v-for="(provider, index) in providers"
            :key="provider.id"
            size="large"
            class="provider-btn"
            :class="{ 'custom-provider': index >= builtinProviders.length }"
            :disabled="initializing || configurationFailed"
            html-type="button"
            @click="providerLogin(provider)"
          >
            <img
              v-if="provider.iconUrl"
              class="provider-icon"
              :src="provider.iconUrl"
              alt=""
              aria-hidden="true"
            />
            <GlobalOutlined v-else class="provider-icon" aria-hidden="true" />
            <span class="provider-content">
              <span class="provider-label">{{ provider.displayName }}</span>
              <span
                v-if="!initializing && !configurationFailed && !provider.configured"
                class="provider-status"
              >
                {{ $t('loginDomain.providerSetupRequired') }}
              </span>
            </span>
          </a-button>
        </div>
      </a-card>

      <footer class="login-footer">© 2026 The Apache Software Foundation.</footer>
    </div>
  </div>
</template>

<style scoped lang="less">
.login-shell {
  position: relative;
  min-height: 100vh;
  width: 100%;
  display: flex;
  flex-direction: column;
  background-color: var(--da-bg-canvas);
  background-image: radial-gradient(
      680px 380px at 50% -60px,
      color-mix(in srgb, var(--da-primary) 13%, transparent),
      transparent 72%
    ),
    radial-gradient(color-mix(in srgb, var(--da-text-faint) 26%, transparent) 1px, transparent 1px);
  background-size:
    100% 100%,
    24px 24px;
}

.login-topbar {
  display: flex;
  justify-content: flex-end;
  padding: 18px 24px;
}

.locale-switcher {
  display: inline-flex;
  align-items: center;
  padding: 3px;
  border-radius: var(--da-radius-md);
  background: var(--da-bg-surface);
  border: 1px solid var(--da-border-subtle);
  gap: 2px;
}

.locale-pill {
  border: none;
  border-radius: 5px;
  background: transparent;
  color: var(--da-text-secondary);
  font-size: 12px;
  font-weight: 500;
  padding: 3px 10px;
  line-height: 18px;
  cursor: pointer;
  transition:
    background-color var(--da-duration-fast) ease,
    color var(--da-duration-fast) ease;

  &:hover:not(.active) {
    color: var(--da-text-primary);
  }

  &.active {
    background: var(--da-primary-soft);
    color: var(--da-text-primary);
    font-weight: 600;
  }
}

.login-stage {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  padding: 16px 20px 40px;
}

.login-card {
  width: 100%;
  max-width: 424px;
  background: var(--da-bg-surface);
  border: 1px solid var(--da-border-subtle);
  border-radius: 12px;
  box-shadow: var(--da-shadow-overlay);

  :deep(.ant-card-body) {
    padding: 32px 28px 28px;
  }
}

.brand-header {
  display: flex;
  align-items: center;
  gap: 14px;
  margin-bottom: 24px;
}

.brand-mark {
  width: 48px;
  height: 48px;
  border-radius: 12px;
  background: var(--da-primary);
  display: flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;

  img {
    width: 28px;
    height: 28px;
  }
}

.brand-title {
  margin: 0 0 4px;
  font-size: 20px;
  font-weight: 600;
  letter-spacing: -0.015em;
  color: var(--da-text-primary);
}

.brand-subtitle {
  margin: 0;
  font-size: 13px;
  color: var(--da-text-muted);
}

.password-method,
.password-form,
.provider-list {
  width: 100%;
}

.password-form {
  :deep(.ant-input::placeholder) {
    color: var(--da-text-muted);
  }

  :deep(.ant-form-item) {
    margin-bottom: 16px;
  }

  :deep(.ant-form-item-label > label) {
    font-size: 13px;
    font-weight: 500;
    color: var(--da-text-secondary);
  }
}

.submit-item {
  margin-bottom: 0 !important;
  margin-top: 6px;
}

.input-icon {
  color: var(--da-text-faint);
}

.pw-toggle {
  border: none;
  background: transparent;
  color: var(--da-text-faint);
  width: 28px;
  height: 28px;
  justify-content: center;
  cursor: pointer;
  display: inline-flex;
  align-items: center;

  &:hover {
    color: var(--da-text-secondary);
  }
}

.login-btn,
.provider-btn {
  width: 100%;
  font-weight: 500;
  border-radius: var(--da-radius-sm);
  transition:
    background-color var(--da-duration-fast) var(--da-ease),
    border-color var(--da-duration-fast) var(--da-ease);
}

.login-btn {
  color: var(--da-primary-contrast);
  color: contrast-color(var(--da-primary));
  box-shadow: none;
}

.login-error {
  text-align: center;
  margin-bottom: 14px;
  color: var(--da-danger);
  font-size: 13px;
}

.auth-divider {
  display: flex;
  align-items: center;
  gap: 12px;
  margin: 20px 0 16px;
  color: var(--da-text-muted);
  font-size: 12px;

  &::before,
  &::after {
    content: '';
    flex: 1;
    height: 1px;
    background: var(--da-border-subtle);
  }
}

.provider-list {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px;
}

.provider-btn {
  display: flex;
  justify-content: center;
  align-items: center;
  gap: 10px;
  min-height: 54px;
  height: auto;
  padding: 6px 10px;
  font-size: 14px;
  border-color: var(--da-border-default);
  color: var(--da-text-default);

  &.custom-provider {
    grid-column: 1 / -1;
    min-height: 44px;
  }

  &:not(:disabled):hover {
    border-color: var(--da-primary-border);
    color: var(--da-text-primary);
    background: var(--da-primary-soft);
  }
}

.provider-icon {
  width: 20px;
  height: 20px;
  font-size: 20px;
  object-fit: contain;
  flex-shrink: 0;
}

.provider-content {
  display: flex;
  flex-direction: column;
  text-align: left;
  white-space: normal;
  overflow-wrap: anywhere;
  line-height: 1.4;
}

.provider-status {
  font-size: 12px;
  font-weight: 400;
  color: var(--da-text-secondary);
}

.login-footer {
  margin-top: 24px;
  font-size: 12px;
  color: var(--da-text-secondary);
  text-align: center;
}

@media (max-width: 480px) {
  .login-topbar {
    padding: 12px 16px;
  }

  .login-stage {
    padding: 10px 14px 24px;
  }

  .login-card :deep(.ant-card-body) {
    padding: 24px 18px;
  }

  .brand-title {
    font-size: 18px;
  }

  .provider-list {
    grid-template-columns: minmax(0, 1fr);
  }

  .provider-btn {
    justify-content: flex-start;
    padding: 10px 14px;
    min-height: 44px;
  }

  .provider-content {
    flex: 1;
    flex-direction: row;
    justify-content: space-between;
    align-items: center;
    gap: 6px;
  }
}
</style>
