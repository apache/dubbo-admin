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
        <a-button size="small" @click="copyYaml">
          <template #icon><CopyOutlined /></template>
          {{ $t('copy') }}
        </a-button>
        <a-button size="small" @click="isHistoryOpen = true">
          {{ $t('flowControlDomain.versionRecords') }}
        </a-button>
      </a-space>
    </div>

    <MonacoEditor
      v-model:modelValue="YAMLValue"
      theme="vs-dark"
      :height="520"
      language="yaml"
      :readonly="isReadonly"
    />

    <RuleHistoryPanel
      v-model:open="isHistoryOpen"
      :title="ruleName"
      kind="condition-rule"
      :rule-name="ruleName"
      @latest-recorded-version-no-change="latestRecordedVersionNo = $event"
      @rollback-success="getRoutingRuleDetail"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { message } from 'ant-design-vue'
import { CopyOutlined } from '@ant-design/icons-vue'
import yaml from 'js-yaml'
import MonacoEditor from '@/components/editor/MonacoEditor.vue'
import { getConditionRuleDetailAPI } from '@/api/service/traffic'
import { HTTP_STATUS } from '@/base/http/constants'
import { copyText } from '@/utils/clipboard'
import RuleHistoryPanel from '../../_shared/RuleHistoryPanel.vue'

const route = useRoute()
const { t } = useI18n()
const ruleName = computed(() => String(route.params?.ruleName || ''))
const isReadonly = ref(true)
const isHistoryOpen = ref(false)
const latestRecordedVersionNo = ref<number | undefined>(undefined)
const YAMLValue = ref('')
let detailRequestSeq = 0
let disposed = false

async function getRoutingRuleDetail() {
  const seq = ++detailRequestSeq
  const targetRuleName = ruleName.value
  const res = await getConditionRuleDetailAPI(targetRuleName)
  if (disposed || seq !== detailRequestSeq || targetRuleName !== ruleName.value) {
    return
  }
  if (res?.code === HTTP_STATUS.SUCCESS && res.data) {
    YAMLValue.value = yaml.dump(res?.data)
  }
}

async function copyYaml() {
  try {
    await copyText(YAMLValue.value)
    message.success(t('copySuccessfully'))
  } catch {
    message.error(t('overviewDomain.copyFailed'))
  }
}

onMounted(() => {
  getRoutingRuleDetail()
})

onBeforeUnmount(() => {
  disposed = true
  detailRequestSeq++
})
</script>
