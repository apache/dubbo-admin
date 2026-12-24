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
  <div class="tag-rule-detail">
    <section class="da-panel">
      <header class="da-panel-header">
        <h3 class="da-panel-title">{{ $t('detailDomain.basicInfo') }}</h3>
        <a-space :size="8">
          <span v-if="latestRecordedVersionNo !== undefined" class="da-meta-tag da-mono">
            {{
              $t('ruleVersionDomain.latestRecordedVersionBadge', {
                versionNo: latestRecordedVersionNo
              })
            }}
          </span>
          <a-button size="small" @click="isHistoryOpen = true">
            {{ $t('flowControlDomain.versionRecords') }}
          </a-button>
        </a-space>
      </header>

      <div class="da-kv-grid">
        <div class="da-kv-item">
          <span class="da-kv-key">{{ $t('flowControlDomain.ruleName') }}</span>
          <div class="da-kv-val">
            <span class="da-mono">{{ tagRuleDetail.key || '—' }}</span>
            <button
              v-if="tagRuleDetail.key"
              type="button"
              class="da-icon-btn"
              :title="$t('copy')"
              @click="copyIt(tagRuleDetail.key)"
            >
              <CopyOutlined />
            </button>
          </div>
        </div>

        <div class="da-kv-item">
          <span class="da-kv-key">{{ $t('flowControlDomain.ruleGranularity') }}</span>
          <div class="da-kv-val">
            <span v-if="tagRuleDetail.scope" class="da-meta-tag">{{ tagRuleDetail.scope }}</span>
            <span v-else class="cell-empty">—</span>
          </div>
        </div>

        <div class="da-kv-item">
          <span class="da-kv-key">{{ $t('flowControlDomain.actionObject') }}</span>
          <div class="da-kv-val">
            <span class="da-mono">{{ actionObj || '—' }}</span>
            <button
              v-if="actionObj"
              type="button"
              class="da-icon-btn"
              :title="$t('copy')"
              @click="copyIt(actionObj)"
            >
              <CopyOutlined />
            </button>
          </div>
        </div>

        <div class="da-kv-item">
          <span class="da-kv-key">{{ $t('flowControlDomain.enabledState') }}</span>
          <div class="da-kv-val">
            <span
              class="da-status-badge"
              :class="tagRuleDetail.enabled ? 'is-active' : 'is-inactive'"
            >
              {{
                tagRuleDetail.enabled
                  ? $t('flowControlDomain.enabled')
                  : $t('flowControlDomain.disabled')
              }}
            </span>
          </div>
        </div>

        <div class="da-kv-item is-full">
          <span class="da-kv-key">{{ $t('flowControlDomain.runTimeEffective') }}</span>
          <div class="da-kv-val">
            <span
              class="da-status-badge"
              :class="tagRuleDetail.runtime ? 'is-active' : 'is-inactive'"
            >
              {{
                tagRuleDetail.runtime
                  ? $t('flowControlDomain.opened')
                  : $t('flowControlDomain.closed')
              }}
            </span>
          </div>
        </div>
      </div>
    </section>

    <section
      v-for="(item, index) in tagRuleDetail.tags"
      :key="index"
      class="da-panel tag-item-panel"
    >
      <header class="da-panel-header">
        <div class="tag-item-head">
          <span class="da-meta-tag da-tabular">#{{ index + 1 }}</span>
          <span class="da-panel-title da-mono">{{ item.name }}</span>
        </div>
      </header>
      <div class="da-panel-body tag-item-body">
        <span class="match-label">{{ $t('flowControlDomain.actuatingRange') }}</span>
        <div v-if="item.match?.length" class="chip-wrap">
          <span v-for="(scope, sIdx) in item.match" :key="sIdx" class="da-rule-chip">
            {{ scope.key }}: {{ Object.keys(scope.value)[0] }}={{ Object.values(scope.value)[0] }}
          </span>
        </div>
        <span v-else class="cell-empty">—</span>
      </div>
    </section>

    <RuleHistoryPanel
      v-model:open="isHistoryOpen"
      :title="tagRuleDetail.key || ruleName"
      kind="tag-rule"
      :rule-name="ruleName"
      @latest-recorded-version-no-change="latestRecordedVersionNo = $event"
    />
  </div>
</template>

<script lang="ts" setup>
import { CopyOutlined } from '@ant-design/icons-vue'
import { message } from 'ant-design-vue'
import {
  type ComponentInternalInstance,
  computed,
  getCurrentInstance,
  onMounted,
  reactive,
  ref
} from 'vue'
import { getTagRuleDetailAPI } from '@/api/service/traffic'
import { useRoute } from 'vue-router'
import { HTTP_STATUS } from '@/base/http/constants'
import { copyText } from '@/utils/clipboard'
import RuleHistoryPanel from '../../_shared/RuleHistoryPanel.vue'

const {
  appContext: {
    config: { globalProperties }
  }
} = getCurrentInstance() as ComponentInternalInstance
const route = useRoute()
const ruleName = computed(() => String(route.params?.ruleName || ''))

const isHistoryOpen = ref(false)
const latestRecordedVersionNo = ref<number | undefined>(undefined)

async function copyIt(v: string) {
  try {
    await copyText(v)
    message.success(globalProperties.$t('messageDomain.success.copy'))
  } catch {
    message.error(globalProperties.$t('overviewDomain.copyFailed'))
  }
}

const tagRuleDetail: any = reactive({
  key: '',
  scope: '',
  enabled: false,
  runtime: false,
  tags: []
})

const actionObj = computed(() => {
  const key = tagRuleDetail.key || ''
  return typeof key === 'string' ? key.split(':')[0] || '' : ''
})

const getTagRuleDetail = async () => {
  const res = await getTagRuleDetailAPI(ruleName.value)
  if (res?.code === HTTP_STATUS.SUCCESS) {
    Object.assign(tagRuleDetail, res.data || {})
  }
}

onMounted(() => {
  getTagRuleDetail()
})
</script>

<style lang="less" scoped>
.tag-rule-detail {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.tag-item-head {
  display: flex;
  align-items: center;
  gap: 8px;
}

.tag-item-body {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.match-label {
  font-size: 12.5px;
  font-weight: 500;
  color: var(--da-text-muted);
}

.chip-wrap {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
</style>
