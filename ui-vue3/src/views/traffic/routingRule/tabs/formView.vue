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
  <div class="__container_routingRule_detail">
    <section class="da-panel detail-section">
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
            <span class="da-mono">{{ conditionRuleDetail.key || '—' }}</span>
            <button
              v-if="conditionRuleDetail.key"
              type="button"
              class="da-icon-btn"
              :title="$t('copy')"
              @click="copyIt(conditionRuleDetail.key)"
            >
              <CopyOutlined />
            </button>
          </div>
        </div>

        <div class="da-kv-item">
          <span class="da-kv-key">{{ $t('flowControlDomain.ruleGranularity') }}</span>
          <div class="da-kv-val">
            <span v-if="conditionRuleDetail.scope" class="da-meta-tag">{{
              conditionRuleDetail.scope
            }}</span>
            <span v-else class="cell-empty">—</span>
          </div>
        </div>

        <div v-if="conditionRuleDetail.scope === 'service'" class="da-kv-item">
          <span class="da-kv-key">{{ $t('version') }}</span>
          <div class="da-kv-val">
            <span class="da-mono">{{ conditionRuleDetail.version || '—' }}</span>
            <button
              v-if="conditionRuleDetail.version"
              type="button"
              class="da-icon-btn"
              :title="$t('copy')"
              @click="copyIt(conditionRuleDetail.version)"
            >
              <CopyOutlined />
            </button>
          </div>
        </div>

        <div v-if="conditionRuleDetail.scope === 'service'" class="da-kv-item">
          <span class="da-kv-key">{{ $t('subset') }}</span>
          <div class="da-kv-val">
            <span class="da-mono">{{ conditionRuleDetail.group || '—' }}</span>
            <button
              v-if="conditionRuleDetail.group"
              type="button"
              class="da-icon-btn"
              :title="$t('copy')"
              @click="copyIt(conditionRuleDetail.group)"
            >
              <CopyOutlined />
            </button>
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
              :class="conditionRuleDetail.enabled ? 'is-active' : 'is-inactive'"
            >
              {{
                conditionRuleDetail.enabled
                  ? $t('flowControlDomain.enabled')
                  : $t('flowControlDomain.disabled')
              }}
            </span>
          </div>
        </div>

        <div class="da-kv-item">
          <span class="da-kv-key">{{ $t('flowControlDomain.faultTolerantProtection') }}</span>
          <div class="da-kv-val">
            <span
              class="da-status-badge"
              :class="conditionRuleDetail.force ? 'is-active' : 'is-inactive'"
            >
              {{
                conditionRuleDetail.force
                  ? $t('flowControlDomain.opened')
                  : $t('flowControlDomain.closed')
              }}
            </span>
          </div>
        </div>

        <div class="da-kv-item">
          <span class="da-kv-key">{{ $t('flowControlDomain.runTimeEffective') }}</span>
          <div class="da-kv-val">
            <span
              class="da-status-badge"
              :class="conditionRuleDetail.runtime ? 'is-active' : 'is-inactive'"
            >
              {{
                conditionRuleDetail.runtime
                  ? $t('flowControlDomain.opened')
                  : $t('flowControlDomain.closed')
              }}
            </span>
          </div>
        </div>
      </div>
    </section>

    <section class="da-panel detail-section">
      <header class="da-panel-header">
        <h3 class="da-panel-title">{{ $t('flowControlDomain.requestParameterMatching') }}</h3>
      </header>
      <div class="da-panel-body match-body">
        <div class="match-group">
          <span class="match-label">{{ $t('flowControlDomain.requestParameterMatching') }}</span>
          <div v-if="requestParameterMatch.length" class="chip-wrap">
            <span v-for="(item, index) in requestParameterMatch" :key="index" class="da-rule-chip">
              {{ item }}
            </span>
          </div>
          <span v-else class="cell-empty">—</span>
        </div>

        <div class="match-divider" />

        <div class="match-group">
          <span class="match-label">{{ $t('flowControlDomain.addressSubsetMatching') }}</span>
          <div v-if="addressSubsetMatch.length" class="chip-wrap">
            <span
              v-for="(item, index) in addressSubsetMatch"
              :key="index"
              class="da-meta-tag da-mono"
            >
              {{ item }}
            </span>
          </div>
          <span v-else class="cell-empty">—</span>
        </div>
      </div>
    </section>

    <RuleHistoryPanel
      v-model:open="isHistoryOpen"
      :title="conditionRuleDetail.key || ruleName"
      kind="condition-rule"
      :rule-name="ruleName"
      @latest-recorded-version-no-change="latestRecordedVersionNo = $event"
    />
  </div>
</template>

<script lang="ts" setup>
import {
  type ComponentInternalInstance,
  computed,
  getCurrentInstance,
  onMounted,
  reactive,
  ref
} from 'vue'
import { CopyOutlined } from '@ant-design/icons-vue'
import { message } from 'ant-design-vue'
import { getConditionRuleDetailAPI } from '@/api/service/traffic'
import { useRoute } from 'vue-router'
import { HTTP_STATUS } from '@/base/http/constants'
import { copyText } from '@/utils/clipboard'
import RuleHistoryPanel from '../../_shared/RuleHistoryPanel.vue'

interface ConditionRuleDetail {
  key: string
  scope: string
  version: string
  group: string
  force?: boolean
  enabled?: boolean
  runtime?: boolean
  conditions: string[]
}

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

const conditionRuleDetail = reactive<ConditionRuleDetail>({
  key: '',
  scope: '',
  version: '',
  group: '',
  conditions: []
})

const actionObj = computed(() => {
  const key = conditionRuleDetail.key || ''
  const arr = typeof key === 'string' ? key.split(':') : []
  return arr[0] || ''
})

const requestParameterMatch = ref<string[]>([])
const addressSubsetMatch = ref<string[]>([])

async function getRoutingRuleDetail() {
  let res = await getConditionRuleDetailAPI(ruleName.value)
  if (res?.code === HTTP_STATUS.SUCCESS) {
    Object.assign(conditionRuleDetail, res?.data || {})

    requestParameterMatch.value = []
    addressSubsetMatch.value = []
    ;(conditionRuleDetail.conditions || []).forEach((item: any) => {
      const arr = String(item).split(' => ')
      const requestMatchArr = (arr[0] || '')
        .split(' & ')
        .map((s) => s.trim())
        .filter(Boolean)
      const addressArr = (arr[1] || '')
        .split(' & ')
        .map((s) => s.trim())
        .filter(Boolean)
      requestParameterMatch.value = requestParameterMatch.value.concat(requestMatchArr)
      addressSubsetMatch.value = addressSubsetMatch.value.concat(addressArr)
    })
  }
}

const getVersionAndGroup = () => {
  const conditionName = ruleName.value
  if (conditionName && conditionRuleDetail.scope === 'service') {
    const arr = conditionName?.split(':')
    conditionRuleDetail.version = arr[1] || ''
    conditionRuleDetail.group = arr[2]?.split('.')[0] || ''
  }
}

onMounted(async () => {
  await getRoutingRuleDetail()
  getVersionAndGroup()
})
</script>

<style lang="less" scoped>
.__container_routingRule_detail {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.match-body {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.match-group {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.match-label {
  font-size: 12.5px;
  font-weight: 500;
  color: var(--da-text-muted);
}

.match-divider {
  height: 1px;
  background: var(--da-border-subtle);
}

.chip-wrap {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
</style>
