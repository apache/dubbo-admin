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
<template>
  <div class="__container_layout_index">
    <a-layout style="height: 100vh">
      <a-layout-sider
        class="layout-sider"
        width="240"
        v-model:collapsed="collapsed"
        theme="light"
        :trigger="null"
        collapsible
      >
        <div class="logo" :class="{ collapsed }">
          <img alt="Dubbo Admin" :src="logo" />
          <span v-if="!collapsed" class="logo-text">Dubbo Admin</span>
        </div>

        <div class="sider-menu-wrap">
          <layout-menu></layout-menu>
        </div>

        <div class="sider-account">
          <a-popover placement="topLeft" trigger="click" overlayClassName="account-popover">
            <a-tooltip
              :title="collapsed ? authState?.userinfo?.username || '' : ''"
              placement="right"
            >
              <button type="button" class="account-trigger" :class="{ collapsed }">
                <a-avatar :size="30" class="account-avatar">
                  <template #icon>
                    <UserOutlined />
                  </template>
                </a-avatar>
                <span v-if="!collapsed" class="account-name">
                  {{ authState?.userinfo?.username || '' }}
                </span>
                <MoreOutlined v-if="!collapsed" class="account-more" />
              </button>
            </a-tooltip>

            <template #content>
              <div class="account-menu">
                <div class="pref-menu-row">
                  <span class="pref-label">{{ $t('accountMenu.language') }}</span>
                  <div class="locale-pills" role="group" :aria-label="$t('accountMenu.language')">
                    <button
                      v-for="opt in i18nConfig.opts"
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
                <div class="pref-menu-row">
                  <span class="pref-label">{{ $t('accountMenu.themeColor') }}</span>
                  <div class="theme-controls">
                    <color-picker
                      :pureColor="PRIMARY_COLOR"
                      @pureColorChange="changeTheme"
                      format="hex6"
                      shape="circle"
                      useType="pure"
                    />
                    <button type="button" class="theme-reset-btn" @click="resetTheme">
                      {{ $t('reset') }}
                    </button>
                  </div>
                </div>
                <div class="pref-divider" />
                <button type="button" class="pref-logout-btn" @click="logoutHandle">
                  <LogoutOutlined />
                  <span>{{ $t('accountMenu.logout') }}</span>
                </button>
              </div>
            </template>
          </a-popover>
        </div>
      </a-layout-sider>

      <a-layout>
        <layout_header :collapsed="collapsed"></layout_header>
        <layout_bread></layout_bread>
        <a-layout-content class="layout-content">
          <router-view :key="routeKey" v-slot="{ Component }">
            <transition name="slide-fade">
              <component :is="Component"> </component>
            </transition>
          </router-view>
        </a-layout-content>
        <a-layout-footer class="layout-footer"
          >© 2026 The Apache Software Foundation.
        </a-layout-footer>
      </a-layout>
    </a-layout>
  </div>
</template>
<script lang="ts" setup>
import { inject, onMounted, provide, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { LogoutOutlined, MoreOutlined, UserOutlined } from '@ant-design/icons-vue'
import layoutMenu from './menu/layout_menu.vue'
import logo from '@/assets/logo.png'
import Layout_header from '@/layout/header/layout_header.vue'
import { PROVIDE_INJECT_KEY } from '@/base/enums/ProvideInject'
import Layout_bread from '@/layout/breadcrumb/layout_bread.vue'
import { LOCAL_STORAGE_THEME, PRIMARY_COLOR, PRIMARY_COLOR_DEFAULT } from '@/base/constants'
import { changeLanguage, localeConfig } from '@/base/i18n'
import { getAuthState, removeAuthState } from '@/utils/AuthUtil'
import { logout } from '@/api/service/login'
import { syncAuthenticatedPrincipal } from '@/auth/session'

const primaryColor = PRIMARY_COLOR
const collapsed = ref<boolean>(false)
provide(PROVIDE_INJECT_KEY.COLLAPSED, collapsed)

const i18nConfig = inject(PROVIDE_INJECT_KEY.LOCALE) as typeof localeConfig
const locale = ref(localeConfig.locale)
function setLocale(val: string) {
  if (locale.value === val) return
  locale.value = val
  localeConfig.locale = val
  changeLanguage(val)
}

const route = useRoute()
const router = useRouter()
const routeKey = ref(route.fullPath)
const authState = ref(getAuthState())

const refreshCurrentRoute = () => {
  routeKey.value = `${route.fullPath}-${Date.now()}`
}
provide(PROVIDE_INJECT_KEY.LAYOUT_ROUTE_KEY, refreshCurrentRoute)

function changeTheme(val: string) {
  localStorage.setItem(LOCAL_STORAGE_THEME, val)
  PRIMARY_COLOR.value = val
}

function resetTheme() {
  localStorage.removeItem(LOCAL_STORAGE_THEME)
  PRIMARY_COLOR.value = PRIMARY_COLOR_DEFAULT
}

function logoutHandle() {
  removeAuthState()
  logout().then(() => {
    router.replace(`/login?redirect=${route.path}`)
  })
}

onMounted(async () => {
  try {
    const principal = await syncAuthenticatedPrincipal()
    authState.value = { state: true, userinfo: { username: principal.username } }
  } catch {
    // The global Admin request interceptor handles an expired session.
  }
})
</script>
<style lang="less" scoped>
.__container_layout_index {
  :deep(.ant-layout-content) {
    padding: 16px !important;
  }

  .layout-sider {
    :deep(.ant-layout-sider-children) {
      display: flex;
      flex-direction: column;
      height: 100%;
      border-right: 1px solid #eef0f4;
    }
  }

  .logo {
    height: 40px;
    margin: 10px 14px;
    padding: 0 12px;
    border-radius: 8px;
    background: v-bind('primaryColor');
    display: flex;
    align-items: center;
    gap: 8px;
    color: white;
    flex-shrink: 0;

    &.collapsed {
      justify-content: center;
      padding: 0;
      margin: 10px 14px;
    }

    img {
      width: 24px;
      height: 24px;
      flex-shrink: 0;
    }

    .logo-text {
      font-size: 18px;
      font-weight: 600;
      letter-spacing: -0.01em;
      white-space: nowrap;
      overflow: hidden;
    }
  }

  .sider-menu-wrap {
    flex: 1;
    overflow-y: auto;
    overflow-x: hidden;
  }

  .sider-account {
    flex-shrink: 0;
    padding: 10px 12px;
    border-top: 1px solid #eef0f4;
    background: #ffffff;
  }

  .account-trigger {
    width: 100%;
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 7px 10px;
    border: none;
    border-radius: 8px;
    background: transparent;
    color: #1f2937;
    cursor: pointer;
    transition: background-color 0.15s ease;

    &:hover {
      background: #f1f5f9;
    }

    &:focus-visible {
      outline: 2px solid v-bind('primaryColor');
      outline-offset: -1px;
    }

    &.collapsed {
      justify-content: center;
      padding: 7px 0;
    }
  }

  .account-avatar {
    background: color-mix(in srgb, v-bind('primaryColor') 12%, #ffffff);
    color: v-bind('primaryColor');
    flex-shrink: 0;
  }

  .account-name {
    flex: 1;
    min-width: 0;
    font-size: 13.5px;
    font-weight: 500;
    text-align: left;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .account-more {
    color: #94a3b8;
    font-size: 16px;
    flex-shrink: 0;
  }

  .layout-content {
    margin: 16px;
    padding: 16px 16px 24px;
    overflow: hidden;
    height: calc(100vh - 140px);
  }

  .layout-footer {
    height: 30px;
    text-align: center;
  }
}
</style>
<style lang="less">
.account-popover .ant-popover-inner {
  padding: 6px;
}

.account-menu {
  min-width: 204px;

  .pref-menu-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    padding: 8px 10px;
  }

  .pref-divider {
    height: 1px;
    margin: 4px 0;
    background: #eef0f4;
  }

  .pref-logout-btn {
    width: 100%;
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 7px 10px;
    border: none;
    border-radius: 6px;
    background: transparent;
    color: #dc2626;
    font-size: 13px;
    cursor: pointer;
    transition: background-color 0.15s ease;

    &:hover {
      background: #fef2f2;
    }
  }

  .pref-label {
    font-size: 13px;
    color: #475569;
  }

  .locale-pills {
    display: inline-flex;
    align-items: center;
    padding: 2px;
    border-radius: 6px;
    background: #f1f5f9;
    gap: 2px;
  }

  .locale-pill {
    border: none;
    border-radius: 4px;
    background: transparent;
    color: #475569;
    font-size: 12px;
    font-weight: 500;
    padding: 2px 9px;
    line-height: 18px;
    cursor: pointer;
    transition:
      background-color 0.15s ease,
      color 0.15s ease;

    &:hover:not(.active) {
      color: #0f172a;
    }

    &.active {
      background: #ffffff;
      color: #0f172a;
      box-shadow: 0 1px 2px rgba(15, 23, 42, 0.08);
    }
  }

  .theme-controls {
    display: inline-flex;
    align-items: center;
    gap: 8px;
  }

  .theme-reset-btn {
    border: 1px solid #e2e8f0;
    border-radius: 4px;
    background: #ffffff;
    color: #475569;
    font-size: 12px;
    padding: 1px 7px;
    cursor: pointer;

    &:hover {
      border-color: #cbd5e1;
      color: #0f172a;
    }
  }
}

.slide-fade-enter-active {
  animation: slide-fade-in 0.5s;
}

@keyframes slide-fade-in {
  0% {
    transform: translateX(80px);
    opacity: 0;
  }

  50% {
    transform: translateX(-2px);
    opacity: 20;
  }
  100% {
    transform: translateX(0);
    opacity: 100;
  }
}

.fade-enter-active {
  animation: fade-in 0.6s ease-in-out;
}

.fade-leave-active {
  animation: fade-in 0.6s reverse;
}

@keyframes fade-in {
  0% {
    transform: scale(0.9);
    opacity: 0;
  }

  100% {
    transform: scale(1);
    opacity: 100;
  }
}
</style>
