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
  <div class="da-panel dynamic-yaml-panel">
    <div class="da-editor-pane-header">
      <a-space :size="8">
        <span class="da-editor-lang-badge">YAML</span>
        <span
          v-if="!viewData.isAdd && latestRecordedVersionNo !== undefined"
          class="da-meta-tag da-mono"
        >
          {{
            $t('ruleVersionDomain.latestRecordedVersionBadge', {
              versionNo: latestRecordedVersionNo
            })
          }}
        </span>
      </a-space>
      <a-space v-if="!viewData.isAdd" :size="8">
        <a-button size="small" @click="isHistoryOpen = true">
          {{ $t('flowControlDomain.versionRecords') }}
        </a-button>
      </a-space>
    </div>

    <a-spin :spinning="loading">
      <div class="editorBox">
        <MonacoEditor
          v-model:modelValue="YAMLValue"
          @change="changeEditor"
          theme="vs-dark"
          height="520px"
          language="yaml"
          :readonly="!isEdit"
        />
      </div>
    </a-spin>

    <div v-if="isEdit" class="da-action-footer">
      <a-button type="primary" :loading="loading" @click="saveConfig">{{ $t('submit') }}</a-button>
      <a-button @click="resetConfig">{{ $t('reset') }}</a-button>
    </div>
  </div>

  <RuleHistoryPanel
    v-if="!viewData.isAdd"
    v-model:open="isHistoryOpen"
    kind="configurator"
    :rule-name="pathId"
    :title="ruleName || pathId"
    @latest-recorded-version-no-change="latestRecordedVersionNo = $event"
  />
</template>

<script setup lang="ts">
import MonacoEditor from '@/components/editor/MonacoEditor.vue'
import { computed, inject, nextTick, onMounted, reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { PROVIDE_INJECT_KEY } from '@/base/enums/ProvideInject'
import {
  addConfiguratorDetail,
  getConfiguratorDetail,
  saveConfiguratorDetail
} from '@/api/service/traffic'
// @ts-ignore
import yaml from 'js-yaml'
import { message } from 'ant-design-vue'
import { PRIMARY_COLOR } from '@/base/constants'
import { ViewDataModel } from '@/views/traffic/dynamicConfig/model/ConfigModel'
import RuleHistoryPanel from '../../_shared/RuleHistoryPanel.vue'

const route = useRoute()
const pathId = computed(() => String(route.params?.pathId || ''))
const isEdit = ref(route.params.isEdit === '1')
const isDrawerOpened = ref(false)
const isHistoryOpen = ref(false)
const loading = ref(false)
const sliderSpan = ref(8)
const TAB_STATE = inject(PROVIDE_INJECT_KEY.TAB_LAYOUT_STATE) as any

const YAMLValue = ref('')
const initValue = ref('')
const ruleName = ref('')
const latestRecordedVersionNo = ref<number | undefined>(undefined)

onMounted(async () => {
  await initConfig()
})
const modify = computed(() => {
  return initValue.value !== JSON.stringify(YAMLValue.value)
})
const viewData = reactive(new ViewDataModel())
async function initConfig() {
  if (TAB_STATE.dynamicConfigForm?.data) {
    viewData.fromData(TAB_STATE.dynamicConfigForm.data)
  } else {
    if (pathId.value === '_tmp') {
      isEdit.value = true
      viewData.isAdd = true
    } else {
      viewData.isAdd = false
      const res = await getConfiguratorDetail({ name: pathId.value })
      viewData.fromApiOutput(res.data)
    }
    TAB_STATE.dynamicConfigForm = reactive({
      data: viewData
    })
  }
  const toApiInput = viewData.toApiInput() as Record<string, any>
  ruleName.value = toApiInput.ruleName
  delete toApiInput.ruleName
  const json = yaml.dump(toApiInput) // 输出为 json 格式
  initValue.value = JSON.stringify(json)
  YAMLValue.value = json
}
async function resetConfig() {
  loading.value = true
  try {
    TAB_STATE.dynamicConfigForm.data = null
    await initConfig()
    message.success('config reset success')
  } finally {
    loading.value = false
  }
}
const router = useRouter()
const parseYAMLObject = (): Record<string, any> => {
  const data = yaml.load(YAMLValue.value)
  if (!data || typeof data !== 'object' || Array.isArray(data)) {
    throw new Error('YAML content must be an object')
  }
  return data
}

async function saveConfig() {
  loading.value = true
  try {
    const data = parseYAMLObject()
    if (viewData.isAdd === true) {
      await addConfiguratorDetail({ name: viewData.basicInfo.key + '.configurators' }, data)
      TAB_STATE.dynamicConfigForm.data = null
      nextTick(() => {
        router.replace('/traffic/dynamicConfig')
        message.success('config add success')
      })
      return
    }
    await saveConfiguratorDetail({ name: pathId.value }, data)
    message.success('config save success')
    TAB_STATE.dynamicConfigForm.data = null
    await initConfig()
  } catch (e: any) {
    if (e instanceof Error) {
      message.error(e.message)
    }
    console.error(e)
  } finally {
    loading.value = false
  }
}

function changeEditor(val: string) {
  viewData.fromApiOutput(yaml.load(val) as any)
}
</script>

<style scoped lang="less">
.editorBox {
  overflow: hidden;
  width: 100%;
}
</style>
