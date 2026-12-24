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
  <div class="da-panel yaml-view-panel">
    <div class="da-editor-pane-header">
      <a-space :size="8">
        <span class="da-editor-lang-badge">YAML</span>
        <span v-if="latestRecordedVersionNo !== undefined" class="da-meta-tag da-mono">
          {{
            $t('ruleVersionDomain.latestRecordedVersionBadge', {
              versionNo: latestRecordedVersionNo
            })
          }}
        </span>
      </a-space>
      <a-space :size="8">
        <a-button size="small" :disabled="!canCopy" @click="copyYaml">
          <template #icon><CopyOutlined /></template>
          {{ $t('copy') }}
        </a-button>
        <a-button size="small" @click="isHistoryOpen = true">
          {{ $t('flowControlDomain.versionRecords') }}
        </a-button>
      </a-space>
    </div>

    <a-alert v-if="loadError" type="error" show-icon :message="loadError" class="yaml-load-alert">
      <template #action>
        <a-button size="small" type="link" @click="loadDetail">
          {{ $t('ruleVersionDomain.reload') }}
        </a-button>
      </template>
    </a-alert>

    <a-spin :spinning="loading">
      <div :class="{ 'is-stale': isStale }">
        <MonacoEditor
          v-model:modelValue="yamlValue"
          theme="vs-dark"
          :height="520"
          language="yaml"
          :readonly="isReadonly"
        />
      </div>
    </a-spin>

    <RuleHistoryPanel
      v-model:open="isHistoryOpen"
      :title="ruleName"
      kind="condition-rule"
      :rule-name="ruleName"
      @latest-recorded-version-no-change="latestRecordedVersionNo = $event"
      @rollback-success="handleRollbackSuccess"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { message } from 'ant-design-vue'
import { CopyOutlined } from '@ant-design/icons-vue'
import MonacoEditor from '@/components/editor/MonacoEditor.vue'
import { getConditionRuleDetailAPI } from '@/api/service/traffic'
import { copyText } from '@/utils/clipboard'
import RuleHistoryPanel from '../../_shared/RuleHistoryPanel.vue'
import { useRuleYamlDetail } from '../../_shared/useRuleYamlDetail'

const route = useRoute()
const { t } = useI18n()
const ruleName = computed(() => String(route.params?.ruleName || ''))
const isReadonly = ref(true)
const isHistoryOpen = ref(false)
const latestRecordedVersionNo = ref<number | undefined>(undefined)

const { yamlValue, loading, isStale, loadError, canCopy, loadDetail, handleRollbackSuccess } =
  useRuleYamlDetail(ruleName, getConditionRuleDetailAPI, t)

async function copyYaml() {
  if (!canCopy.value) return
  try {
    await copyText(yamlValue.value)
    message.success(t('copySuccessfully'))
  } catch {
    message.error(t('overviewDomain.copyFailed'))
  }
}
</script>

<style scoped lang="less">
.yaml-load-alert {
  margin: 12px 14px 0;
}

.is-stale {
  opacity: 0.55;
  pointer-events: none;
}
</style>
