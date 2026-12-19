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
import { computed, onMounted, reactive, ref } from 'vue'
import { login, type AuthProvider } from '@/api/service/login'
import { useRoute, useRouter } from 'vue-router'
import { message } from 'ant-design-vue'
import {
  EyeInvisibleOutlined,
  EyeOutlined,
  LockOutlined,
  UserOutlined
} from '@ant-design/icons-vue'
import { changeLanguage, i18n, localeConfig } from '@/base/i18n'
import { resolveActiveMesh, useMeshStore } from '@/stores/mesh'
import { meshesSearch } from '@/api/service/globalSearch'
import { loadAuthConfiguration, providerLoginURL, syncAuthenticatedPrincipal } from '@/auth/session'
import logo from '@/assets/logo.png'

defineOptions({ name: 'AdminLogin' })

const userinfo = reactive({ username: '', password: '' })
const methods = ref<string[]>([])
const providers = ref<AuthProvider[]>([])
const loadingConfiguration = ref(true)
const submitting = ref(false)
const showPassword = ref(false)
const locale = ref(localeConfig.locale)
const passwordEnabled = computed(() => methods.value.includes('password'))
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

onMounted(async () => {
  try {
    const configuration = await loadAuthConfiguration()
    methods.value = configuration.methods ?? []
    providers.value = configuration.providers ?? []
    try {
      await syncAuthenticatedPrincipal()
      await router.replace(redirect)
    } catch {
      // No active Admin session: remain on the login page.
    }
  } catch {
    message.error(i18n.global.t('loginDomain.authFail'))
  } finally {
    loadingConfiguration.value = false
  }
})

async function loginHandle() {
  if (submitting.value) return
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
    message.error(i18n.global.t('loginDomain.authFail'))
  } finally {
    submitting.value = false
  }
}

function providerLogin(providerID: string) {
  window.location.assign(providerLoginURL(providerID))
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
      <a-card class="login-card" :bordered="false" :loading="loadingConfiguration">
        <div class="brand-header">
          <div class="brand-mark">
            <img :src="logo" alt="Dubbo Admin" />
          </div>
          <h1 class="brand-title">{{ $t('loginDomain.title') }}</h1>
          <p class="brand-subtitle">{{ $t('loginDomain.subtitle') }}</p>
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

        <div v-if="passwordEnabled && providers.length" class="auth-divider">
          <span>{{ $t('loginDomain.orContinueWith') }}</span>
        </div>

        <a-row v-if="providers.length" class="provider-list">
          <a-button
            v-for="provider in providers"
            :key="provider.id"
            size="large"
            class="provider-btn"
            @click="providerLogin(provider.id)"
          >
            <img
              v-if="provider.iconUrl"
              class="provider-icon"
              :src="provider.iconUrl"
              alt=""
              aria-hidden="true"
            />
            <span class="provider-label">{{ provider.displayName }}</span>
          </a-button>
        </a-row>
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
    radial-gradient(rgba(148, 163, 184, 0.28) 1px, transparent 1px);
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
    color: var(--da-primary);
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
  max-width: 400px;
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
  flex-direction: column;
  align-items: center;
  text-align: center;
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
  margin-bottom: 14px;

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
  padding: 0 2px;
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
}

.auth-divider {
  display: flex;
  align-items: center;
  gap: 12px;
  margin: 20px 0 16px;
  color: var(--da-text-faint);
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
  gap: 10px;
}

.provider-btn {
  position: relative;
  border-color: var(--da-border-default);
  color: var(--da-text-default);

  &:hover {
    border-color: var(--da-primary-border);
    color: var(--da-primary);
    background: var(--da-primary-soft);
  }
}

.provider-icon {
  position: absolute;
  top: 50%;
  left: 16px;
  width: 18px;
  height: 18px;
  transform: translateY(-50%);
}

.login-footer {
  margin-top: 24px;
  font-size: 12px;
  color: var(--da-text-faint);
}
</style>
