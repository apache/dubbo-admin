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
  <div class="__container_app_detail">
    <section class="da-panel">
      <header class="da-panel-header">
        <h3 class="da-panel-title">{{ $t('detailDomain.basicInfo') }}</h3>
      </header>
      <div class="da-kv-grid">
        <div v-for="(v, key) in basicEntries" :key="key" class="da-kv-item">
          <span class="da-kv-key">{{ $t('applicationDomain.' + key) }}</span>
          <div class="da-kv-val">
            <span v-if="formatScalar(v)" class="da-mono">{{ formatScalar(v) }}</span>
            <span v-else class="cell-empty">—</span>
            <button
              v-if="key === 'appName' && formatScalar(v)"
              type="button"
              class="da-icon-btn"
              :title="$t('copy')"
              @click="copyIt(formatScalar(v))"
            >
              <CopyOutlined />
            </button>
          </div>
        </div>
      </div>
    </section>

    <section class="da-panel">
      <header class="da-panel-header">
        <h3 class="da-panel-title">{{ $t('detailDomain.metadataList') }}</h3>
      </header>
      <div class="da-kv-grid">
        <div v-for="(v, key) in metadataEntries" :key="key" class="da-kv-item is-full">
          <span class="da-kv-key">{{ $t('applicationDomain.' + key) }}</span>
          <div class="da-kv-val val-list-wrap">
            <template v-if="toList(v).length">
              <div class="chip-list">
                <button
                  v-for="(item, idx) in toList(v)"
                  :key="idx"
                  type="button"
                  class="copyable-chip da-mono"
                  :title="$t('copy')"
                  @click="copyIt(item)"
                >
                  <span>{{ item }}</span>
                  <CopyOutlined class="chip-copy-icon" />
                </button>
              </div>
            </template>
            <span v-else class="cell-empty">—</span>
          </div>
        </div>
      </div>
    </section>
  </div>
</template>

<script setup lang="ts">
import { getApplicationDetail } from '@/api/service/app'
import { computed, onMounted, reactive, getCurrentInstance } from 'vue'
import { CopyOutlined } from '@ant-design/icons-vue'
import { message } from 'ant-design-vue'
import type { ComponentInternalInstance } from 'vue'
import { useRoute } from 'vue-router'
import { copyText } from '@/utils/clipboard'

const route = useRoute()

const apiData: any = reactive({})

const {
  appContext: {
    config: { globalProperties }
  }
} = getCurrentInstance() as ComponentInternalInstance

const detailMap = reactive<{
  basic: Record<string, any>
  metadata: Record<string, any>
}>({
  basic: {},
  metadata: {}
})

const basicEntries = computed(() =>
  Object.fromEntries(Object.entries(detailMap.basic).filter(([, v]) => v !== undefined))
)

const metadataEntries = computed(() =>
  Object.fromEntries(Object.entries(detailMap.metadata).filter(([, v]) => v !== undefined))
)

function toList(val: any): string[] {
  if (!val) return []
  if (Array.isArray(val)) return val.map((x) => String(x)).filter(Boolean)
  return [String(val)]
}

function formatScalar(val: any): string {
  if (val === null || val === undefined) return ''
  if (Array.isArray(val)) return val.filter(Boolean).join(', ')
  return String(val)
}

onMounted(async () => {
  const appNameParam: any = route.params?.pathId
  apiData.detail = await getApplicationDetail(appNameParam)
  const {
    appName,
    rpcProtocols,
    dubboVersions,
    dubboPorts,
    serialProtocols,
    appTypes,
    images,
    workloads,
    deployClusters,
    registerClusters,
    registerModes
  } = apiData.detail.data || {}

  detailMap.basic = {
    appName,
    appTypes,
    rpcProtocols,
    serialProtocols,
    dubboPorts,
    dubboVersions
  }
  detailMap.metadata = {
    deployClusters,
    registerClusters,
    registerModes,
    workloads,
    images
  }
})

async function copyIt(v: string) {
  try {
    await copyText(v)
    message.success(globalProperties.$t('messageDomain.success.copy'))
  } catch {
    message.error(globalProperties.$t('overviewDomain.copyFailed'))
  }
}
</script>
<style lang="less" scoped>
.__container_app_detail {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.val-list-wrap {
  justify-content: flex-start;
}

.chip-list {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.copyable-chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 3px 10px;
  border-radius: var(--da-radius-sm);
  border: 1px solid var(--da-border-default);
  background: var(--da-bg-subtle);
  color: var(--da-text-default);
  font-size: 12.5px;
  cursor: pointer;
  max-width: 100%;
  word-break: break-all;
  text-align: left;
  transition:
    border-color var(--da-duration-fast) ease,
    background-color var(--da-duration-fast) ease,
    color var(--da-duration-fast) ease;

  &:hover {
    border-color: var(--da-primary-border);
    background: var(--da-primary-soft);
    color: var(--da-primary);

    .chip-copy-icon {
      opacity: 1;
    }
  }
}

.chip-copy-icon {
  font-size: 12px;
  opacity: 0.55;
  flex-shrink: 0;
}
</style>
