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
import { RouterView } from 'vue-router'
import enUS from 'ant-design-vue/es/locale/en_US'
import zhCN from 'ant-design-vue/es/locale/zh_CN'
import { provide, reactive, watch, watchEffect } from 'vue'
import dayjs from 'dayjs'
import { PROVIDE_INJECT_KEY } from '@/base/enums/ProvideInject'
import { PRIMARY_COLOR, PRIMARY_COLOR_R } from '@/base/constants'
import { i18n, localeConfig } from '@/base/i18n'

dayjs.locale('en')

const i18nConfig = reactive(localeConfig)
watch(i18nConfig, (val) => {
  dayjs.locale(val.locale)
})

provide(PROVIDE_INJECT_KEY.LOCALE, i18nConfig)

watchEffect(() => {
  if (typeof document !== 'undefined') {
    document.documentElement.style.setProperty('--da-primary', PRIMARY_COLOR.value)
    document.documentElement.style.setProperty('--da-primary-contrast', PRIMARY_COLOR_R.value)
  }
})

const localeGlobal = reactive(i18n.global.locale)
</script>

<template>
  <a-config-provider
    :locale="localeGlobal === 'en' ? enUS : zhCN"
    :theme="{
      token: {
        colorPrimary: PRIMARY_COLOR,
        colorLink: PRIMARY_COLOR,
        colorBgLayout: '#f5f7fa',
        colorBorderSecondary: '#eef0f4',
        colorTextHeading: '#0f172a',
        borderRadius: 6
      }
    }"
  >
    <RouterView />
  </a-config-provider>
</template>

<style lang="less">
// Display a sub-card in a card to display the data
.description-item-card {
  :deep(.ant-card-body) {
    padding: 10px 14px;
  }

  width: 100%;
  border: 1px solid var(--da-border-subtle);
  border-radius: var(--da-radius-md);
  background: var(--da-bg-subtle);
}

// Display description fields or interactive text in a card
.description-item-content {
  margin-bottom: 0;

  &.no-card {
    padding-left: 0;
  }

  &.with-card {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    cursor: pointer;
    transition: color var(--da-duration-fast) ease;

    &:hover {
      color: var(--da-primary);
    }
  }
}
</style>
