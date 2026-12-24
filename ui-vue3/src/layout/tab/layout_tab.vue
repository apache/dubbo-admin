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
  <div class="__container_router_tab_index">
    <div :key="key" class="tab-layout-shell">
      <div v-if="tabRoute.meta.tab" class="header">
        <div class="header-top">
          <button
            type="button"
            class="back-btn"
            :aria-label="$t('goBack')"
            @click="router.replace(tabRoute.meta.back || '../')"
          >
            <ArrowLeftOutlined class="back" />
          </button>
          <div class="header-title-wrap">
            <TAB_HEADER_TITLE :route="tabRoute" />
          </div>
        </div>
        <a-tabs
          class="header-tabs"
          @change="handleTabChange(activeKey)"
          v-model:activeKey="activeKey"
        >
          <a-tab-pane :key="v.name" v-for="v in tabRouters.filter((x: any) => !x.meta.hidden)">
            <template #tab>
              <span class="tab-label">
                <NavIcon v-if="v.meta.icon" class="tab-icon" :icon="v.meta.icon" />
                <span>{{ $t(v.name) }}</span>
              </span>
            </template>
          </a-tab-pane>
        </a-tabs>
      </div>

      <a-spin class="tab-spin" :spinning="transitionFlag">
        <div id="layout-tab-body" class="tab-body">
          <router-view :key="routerKey" v-if="!transitionFlag" />
        </div>
      </a-spin>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, provide, reactive, ref } from 'vue'
import { ArrowLeftOutlined } from '@ant-design/icons-vue'
import NavIcon from '@/components/NavIcon.vue'
import { useRoute, useRouter } from 'vue-router'
import _ from 'lodash'

import { PRIMARY_COLOR, TAB_HEADER_TITLE } from '@/base/constants'
import { PROVIDE_INJECT_KEY } from '@/base/enums/ProvideInject'
const TAB_STATE = reactive({})
provide(PROVIDE_INJECT_KEY.TAB_LAYOUT_STATE, TAB_STATE)
const router = useRouter()
const tabRoute = useRoute()
let __ = PRIMARY_COLOR

let meta: any = tabRoute.meta
const tabRouters = computed(() => {
  let meta: any = tabRoute.meta
  return meta?.parent?.children?.filter((x: any): any => x.meta.tab)
})
const routerKey = computed(() => {
  return String(tabRoute.name || '') + '_' + _.uniqueId()
})
let activeKey = ref(String(tabRoute.name || ''))
let transitionFlag = ref(false)
let key = _.uniqueId('__tab_page')

function handleTabChange(tabKey: string) {
  router.push({
    name: tabKey,
    params: tabRoute.params,
    query: tabRoute.query
  })
}

router.beforeEach((to, from, next) => {
  key = _.uniqueId('__tab_page')
  transitionFlag.value = true
  activeKey.value = <string>to.name
  next()
  setTimeout(() => {
    transitionFlag.value = false
  }, 500)
})
</script>
<style lang="less" scoped>
.__container_router_tab_index {
  height: 100%;
  display: flex;
  flex-direction: column;
  min-height: 0;

  .tab-layout-shell {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
  }

  :deep(.ant-spin-nested-loading) {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
  }

  :deep(.ant-spin-container) {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
  }

  .tab-body {
    flex: 1;
    min-height: 0;
    overflow: auto;
    padding-bottom: 24px;
  }

  :deep(.tab-spin) {
    margin-top: 20vh;
  }

  :deep(.ant-tabs-nav) {
    margin: 0;

    &::before {
      border-bottom: none;
    }
  }

  .header {
    flex-shrink: 0;
    background: var(--da-bg-surface);
    border: 1px solid var(--da-border-subtle);
    padding: 14px 18px 0;
    border-radius: var(--da-radius-lg);
    margin-bottom: 14px;
  }

  .header-top {
    display: flex;
    align-items: center;
    gap: 10px;
    margin-bottom: 6px;
    min-width: 0;
  }

  .header-title-wrap {
    flex: 1;
    min-width: 0;
  }

  .back-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 32px;
    height: 32px;
    border: 1px solid var(--da-border-subtle);
    border-radius: var(--da-radius-sm);
    background: var(--da-bg-subtle);
    color: var(--da-text-secondary);
    cursor: pointer;
    flex-shrink: 0;
    transition:
      background-color var(--da-duration-fast) ease,
      border-color var(--da-duration-fast) ease,
      color var(--da-duration-fast) ease;

    &:hover {
      background: var(--da-primary-soft);
      border-color: var(--da-primary-border);
      color: var(--da-primary);
    }
  }

  .back {
    font-size: 14px;
  }

  .tab-label {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    font-size: 13.5px;
  }

  .tab-icon {
    font-size: 15px;
  }
}
</style>
