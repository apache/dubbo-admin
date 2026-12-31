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
import { RouterView, useRoute } from 'vue-router'
import enUS from 'ant-design-vue/es/locale/en_US'
import zhCN from 'ant-design-vue/es/locale/zh_CN'
import { computed, provide, reactive, ref, watch } from 'vue'
import dayjs from 'dayjs'
import { QuestionCircleOutlined, SlackOutlined } from '@ant-design/icons-vue'
import { PROVIDE_INJECT_KEY } from '@/base/enums/ProvideInject'
import { PRIMARY_COLOR } from '@/base/constants'
import { i18n, localeConfig } from '@/base/i18n'
import { useChatIdentity } from '@/auth/useChatIdentity'
import { useLogout } from '@/auth/session'
import { authenticatedSubject, logoutState } from '@/utils/AuthUtil'
import AgentDrawer from '@/components/AgentDrawer.vue'

dayjs.locale('en')

const i18nConfig = reactive(localeConfig)
watch(i18nConfig, (val) => {
  dayjs.locale(val.locale)
})

provide(PROVIDE_INJECT_KEY.LOCALE, i18nConfig)

/**
 * this function is showing some tips about our Q&A
 * TODO
 */
function globalQuestion() {
  // devTool.todo('show Q&A tips')
  window.open('https://cn.dubbo.apache.org/zh-cn/overview/what/')
}

const localeGlobal = reactive(i18n.global.locale)

const route = useRoute()
const signOut = useLogout()
const verifying = useChatIdentity()
const checkingIdentity = computed(() => verifying.value || logoutState.value !== 'idle')
const signedOut = computed(
  () =>
    route.name && route.name !== 'Login' && !authenticatedSubject.value && !checkingIdentity.value
)
provide(PROVIDE_INJECT_KEY.CHECKING_IDENTITY, checkingIdentity)
const chatPortals = ref<HTMLElement>()
const chatContainer = () => chatPortals.value ?? document.body
const chatOwner = computed(() =>
  route.name && route.name !== 'Login' ? authenticatedSubject.value : ''
)
const agentDrawerOpen = ref(false)
watch(chatOwner, () => {
  agentDrawerOpen.value = false
})

const openAgentDrawer = () => {
  agentDrawerOpen.value = true
}
</script>

<template>
  <a-config-provider
    :locale="localeGlobal === 'en' ? enUS : zhCN"
    :theme="{
      token: {
        colorPrimary: PRIMARY_COLOR
      }
    }"
  >
    <a-config-provider :get-popup-container="chatContainer">
      <div v-show="logoutState === 'idle' && !signedOut" class="console-root">
        <RouterView />
      </div>
    </a-config-provider>
    <section v-if="logoutState !== 'idle' || signedOut" class="session-status" role="status">
      <template v-if="logoutState === 'pending'">{{ i18n.global.t('signingOut') }}</template>
      <template v-else-if="logoutState === 'failed'">
        {{ i18n.global.t('signOutFailed') }}
        <button type="button" @click="signOut">{{ i18n.global.t('retrySignOut') }}</button>
      </template>
      <template v-else>
        {{ i18n.global.t('signedOut') }}
        <RouterLink :to="{ path: '/login', query: { redirect: route.fullPath } }">{{
          i18n.global.t('signInAgain')
        }}</RouterLink>
      </template>
    </section>

    <a-float-button
      v-if="chatOwner && !checkingIdentity"
      type="primary"
      :style="{
        right: '100px'
      }"
      @click="openAgentDrawer"
    >
      <template #icon>
        <SlackOutlined />
      </template>
    </a-float-button>

    <a-float-button type="primary" class="__global_float_button_question" @click="globalQuestion">
      <template #icon>
        <QuestionCircleOutlined />
      </template>
    </a-float-button>

    <!-- Cover teleported dialogs as well as the drawer while verifying the
         shared login cookie. A same-account tab switch retains the draft. -->
    <div ref="chatPortals" v-show="!checkingIdentity && !signedOut">
      <a-config-provider :get-popup-container="chatContainer">
        <AgentDrawer v-if="chatOwner" :key="chatOwner" v-model:agentDrawerOpen="agentDrawerOpen" />
      </a-config-provider>
    </div>
  </a-config-provider>
</template>

<style lang="less">
.__global_float_button_question {
  right: 24px;
}

.console-root {
  display: contents;
}
.session-status {
  position: fixed;
  inset: 0;
  z-index: 2000;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 12px;
  background: white;
  button,
  a {
    color: v-bind('PRIMARY_COLOR');
    cursor: pointer;
    text-decoration: underline;
  }
}

#nprogress .bar {
  background: #000000 !important;
}

//If you want to show multiple cards, I think you maybe need this style to beautify
._detail {
  box-shadow: 8px 8px 4px rgba(162, 162, 162, 0.19);
}

//Display a sub-card in a card to display the data
.description-item-card {
  :deep(.ant-card-body) {
    padding: 10px;
  }

  width: 80%;
  margin-left: 20px;
  border: 1px dashed rgba(162, 162, 162, 0.19);
}

//Display description fields or interactive text in a card
.description-item-content {
  &.no-card {
    padding-left: 20px;
  }

  &.with-card:hover {
    color: v-bind('PRIMARY_COLOR');
  }
}

//The monitoring tab styles are highly uniform
.__container_tabDemo3 {
  .option {
    padding-left: 16px;

    .btn {
      margin-right: 10px;
    }
  }

  :deep(.spin) {
    margin-top: 30px;
  }
}

//Global style for clickable links in tables
.app-link {
  display: inline-block;
  max-width: 100%;
  padding: 4px 10px 4px 4px;
  border-radius: 4px;
  color: v-bind('PRIMARY_COLOR');
  cursor: pointer;
  word-wrap: break-word;
  word-break: break-all;

  &:hover {
    background: rgba(133, 131, 131, 0.13);
  }
}
</style>
