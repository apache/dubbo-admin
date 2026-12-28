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
        breakpoint="md"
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
                <a
                  class="pref-link-btn"
                  href="https://cn.dubbo.apache.org/zh-cn/overview/mannual/admin/"
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  <span class="pref-link-left">
                    <QuestionCircleOutlined />
                    <span>{{ $t('headerDocs') }}</span>
                  </span>
                  <ExportOutlined class="pref-link-ext" />
                </a>
                <button type="button" class="pref-logout-btn" @click="logoutHandle">
                  <LogoutOutlined />
                  <span>{{ $t('accountMenu.logout') }}</span>
                </button>
              </div>
            </template>
          </a-popover>
        </div>
      </a-layout-sider>

      <a-layout class="layout-main">
        <layout_header :collapsed="collapsed"></layout_header>
        <layout_bread></layout_bread>
        <a-layout-content class="layout-content">
          <router-view :key="routeKey" v-slot="{ Component }">
            <transition name="da-page-fade" mode="out-in">
              <component :is="Component" />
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
import {
  ExportOutlined,
  LogoutOutlined,
  MoreOutlined,
  QuestionCircleOutlined,
  UserOutlined
} from '@ant-design/icons-vue'
import layoutMenu from './menu/layout_menu.vue'
import logo from '@/assets/logo.png'
import Layout_header from '@/layout/header/layout_header.vue'
import { PROVIDE_INJECT_KEY } from '@/base/enums/ProvideInject'
import Layout_bread from '@/layout/breadcrumb/layout_bread.vue'
import {
  LOCAL_STORAGE_THEME,
  PRIMARY_COLOR,
  PRIMARY_COLOR_DEFAULT,
  PRIMARY_COLOR_R
} from '@/base/constants'
import { changeLanguage, localeConfig } from '@/base/i18n'
import { getAuthState, removeAuthState } from '@/utils/AuthUtil'
import { logout } from '@/api/service/login'
import { syncAuthenticatedPrincipal } from '@/auth/session'

const primaryColor = PRIMARY_COLOR
const primaryContrast = PRIMARY_COLOR_R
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
  .layout-main {
    min-width: 0;
    height: 100vh;
    display: flex;
    flex-direction: column;
    background: var(--da-bg-canvas);
  }

  .layout-sider {
    :deep(.ant-layout-sider-children) {
      display: flex;
      flex-direction: column;
      height: 100%;
      border-right: 1px solid var(--da-border-subtle);
      background: var(--da-bg-surface);
    }
  }

  .logo {
    height: 40px;
    margin: 10px 14px;
    padding: 0 12px;
    border-radius: var(--da-radius-md);
    background: v-bind('primaryColor');
    display: flex;
    align-items: center;
    gap: 8px;
    color: v-bind('primaryContrast');
    flex-shrink: 0;
    transition: background-color var(--da-duration-fast) ease;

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
      font-size: 17px;
      font-weight: 600;
      letter-spacing: -0.015em;
      white-space: nowrap;
      overflow: hidden;
    }
  }

  .sider-menu-wrap {
    flex: 1;
    overflow-y: auto;
    overflow-x: hidden;
    padding: 4px 6px;
  }

  .sider-account {
    flex-shrink: 0;
    padding: 10px 12px;
    border-top: 1px solid var(--da-border-subtle);
    background: var(--da-bg-surface);
  }

  .account-trigger {
    width: 100%;
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 7px 10px;
    border: none;
    border-radius: var(--da-radius-md);
    background: transparent;
    color: var(--da-text-default);
    cursor: pointer;
    transition: background-color var(--da-duration-fast) ease;

    &:hover {
      background: var(--da-bg-hover);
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
    color: var(--da-text-faint);
    font-size: 16px;
    flex-shrink: 0;
  }

  .layout-content {
    flex: 1;
    min-height: 0;
    padding: 12px 20px 18px;
    overflow-y: auto;
    overflow-x: hidden;
    background: var(--da-bg-canvas);
  }

  .layout-footer {
    flex-shrink: 0;
    padding: 8px 20px;
    background: transparent;
    color: var(--da-text-faint);
    font-size: 12px;
    line-height: 1.4;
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

  .pref-link-btn {
    width: 100%;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 7px 10px;
    border-radius: 6px;
    color: #334155;
    font-size: 13px;
    text-decoration: none;
    transition:
      background-color 0.15s ease,
      color 0.15s ease;

    &:hover {
      background: #f1f5f9;
      color: #0f172a;
    }
  }

  .pref-link-left {
    display: inline-flex;
    align-items: center;
    gap: 8px;
  }

  .pref-link-ext {
    font-size: 12px;
    color: #94a3b8;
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

.da-page-fade-enter-active,
.da-page-fade-leave-active {
  transition:
    opacity var(--da-duration-fast) ease,
    transform var(--da-duration-fast) var(--da-ease);
}

.da-page-fade-enter-from {
  opacity: 0;
  transform: translateY(3px);
}

.da-page-fade-leave-to {
  opacity: 0;
}
</style>
