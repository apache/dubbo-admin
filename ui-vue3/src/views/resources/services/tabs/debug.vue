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
  <section class="service-debug-workbench">
    <a-spin :spinning="loadingMethods">
      <div v-if="!loadingMethods && methodList.length === 0" class="workbench-empty">
        <a-empty :image="Empty.PRESENTED_IMAGE_SIMPLE" :description="emptyDescription" />
      </div>

      <div v-else class="workbench-layout">
        <!-- Left Sidebar: Method List -->
        <aside class="method-sidebar">
          <div class="sidebar-header">
            <span class="sidebar-title">{{ $t('debugDomain.methodList') }}</span>
            <span class="method-count">{{ methodList.length }}</span>
          </div>

          <div v-if="methodList.length > 5" class="sidebar-search">
            <a-input
              v-model:value="methodKeyword"
              size="small"
              allow-clear
              :placeholder="$t('debugDomain.filterMethodPlaceholder')"
            />
          </div>

          <div v-if="filteredMethods.length === 0" class="method-empty-hint">
            {{ $t('debugDomain.noMatchedMethod') }}
          </div>
          <ul v-else class="method-list" :aria-label="$t('debugDomain.methodList')">
            <li v-for="entry in filteredMethods" :key="entry.key">
              <button
                type="button"
                class="method-item"
                :class="{ active: activeKey === entry.key }"
                :title="entry.method.signature || entry.method.methodName"
                :aria-current="activeKey === entry.key ? 'true' : undefined"
                @click="onTabChange(entry.key)"
              >
                <span class="method-name">{{ entry.method.methodName }}</span>
                <span class="method-args-badge">
                  {{ entry.method.parameterTypes?.length || 0 }} {{ $t('debugDomain.paramsUnit') }}
                </span>
              </button>
            </li>
          </ul>
        </aside>

        <!-- Right Main Area: Execution Bar + Request/Response Split -->
        <div class="workbench-main">
          <!-- Top Execution Toolbar -->
          <header class="execution-toolbar">
            <div class="toolbar-instance">
              <span class="toolbar-label">{{ $t('debugDomain.targetInstance') }}</span>
              <a-select
                v-model:value="instanceName"
                :options="providerInstanceOptions"
                :loading="loadingProviders"
                :disabled="providerInstanceOptions.length === 0"
                :placeholder="
                  !loadingProviders && providerInstanceOptions.length === 0
                    ? $t('debugDomain.noAvailableInstance')
                    : $t('debugDomain.selectInstancePlaceholder')
                "
                show-search
                option-filter-prop="label"
                allow-clear
                class="instance-select"
              />
            </div>

            <div class="toolbar-controls">
              <span class="toolbar-label">{{ t('debugDomain.mode') }}</span>
              <a-select
                v-model:value="generic"
                :options="genericOptions"
                :aria-label="t('debugDomain.mode')"
                style="min-width: 150px"
              />
              <div class="timeout-control">
                <span class="toolbar-label">{{ $t('debugDomain.timeout') }}</span>
                <a-input-number
                  v-model:value="timeout"
                  :min="0"
                  :step="500"
                  class="timeout-input"
                />
                <span class="unit-text">ms</span>
              </div>

              <a-button
                class="attachments-btn"
                :class="{ 'has-items': attachmentCount > 0 }"
                @click="attachmentsModalOpen = true"
              >
                <template #icon><edit-outlined /></template>
                Attachments ({{ attachmentCount }})
              </a-button>

              <a-button
                type="primary"
                class="invoke-btn"
                :disabled="!instanceName || !currentMethodDetail"
                :loading="loadingInvoke"
                @click="handleInvoke"
              >
                <template #icon><caret-right-outlined /></template>
                {{ $t('debugDomain.sendRequest') }}
              </a-button>
            </div>
            <div v-if="selectedProvider" class="provider-info">
              <span>generic: {{ selectedProvider.generic || t('debugDomain.undeclared') }}</span>
              <span
                >serialization:
                {{ selectedProvider.serialization || t('debugDomain.undeclared') }}</span
              >
              <span
                >preferSerialization:
                {{ selectedProvider.preferSerialization || t('debugDomain.undeclared') }}</span
              >
              <span v-if="providerHint">{{ providerHint }}</span>
            </div>
            <span v-if="generic === 'false'" class="toolbar-label">{{
              t('debugDomain.directLimit')
            }}</span>
          </header>

          <!-- Request / Response Split Panes -->
          <a-spin :spinning="loadingDetail">
            <div class="panes-grid">
              <!-- Request Pane -->
              <div class="io-pane">
                <div class="pane-header">
                  <div class="pane-tabs" role="group" :aria-label="$t('debugDomain.requestBody')">
                    <button
                      type="button"
                      class="pane-tab"
                      :class="{ active: requestPaneTab === 'body' }"
                      :aria-pressed="requestPaneTab === 'body'"
                      @click="requestPaneTab = 'body'"
                    >
                      {{ $t('debugDomain.requestBody') }}
                      <span class="format-pill">JSON</span>
                    </button>
                    <button
                      type="button"
                      class="pane-tab"
                      :class="{ active: requestPaneTab === 'schema' }"
                      :aria-pressed="requestPaneTab === 'schema'"
                      @click="requestPaneTab = 'schema'"
                    >
                      {{ $t('debugDomain.inputSchema') }}
                      <span class="count-pill">{{ enterParamType.length }}</span>
                    </button>
                  </div>

                  <div v-if="requestPaneTab === 'body'" class="pane-actions">
                    <button type="button" class="text-action" @click="formatRequestJson">
                      {{ $t('debugDomain.formatJson') }}
                    </button>
                    <button
                      type="button"
                      class="text-action"
                      :disabled="!currentMethodDetail"
                      @click="resetRequestTemplate"
                    >
                      {{ $t('debugDomain.resetTemplate') }}
                    </button>
                  </div>
                </div>

                <div v-show="requestPaneTab === 'body'" class="editor-body">
                  <monaco-editor
                    v-model="requestValue"
                    :editor-id="`requestEditor-${activeKey}`"
                    height="360px"
                    class="monaco-container"
                  />
                </div>

                <div v-show="requestPaneTab === 'schema'" class="schema-body">
                  <a-tree
                    v-if="enterParamType.length > 0"
                    block-node
                    :tree-data="enterParamType"
                    default-expand-all
                  />
                  <div v-else class="pane-empty-hint">{{ $t('debugDomain.noInputParams') }}</div>
                </div>
              </div>

              <!-- Response Pane -->
              <div class="io-pane">
                <div class="pane-header">
                  <div
                    class="pane-tabs"
                    role="group"
                    :aria-label="$t('debugDomain.responseResult')"
                  >
                    <button
                      type="button"
                      class="pane-tab"
                      :class="{ active: responsePaneTab === 'body' }"
                      :aria-pressed="responsePaneTab === 'body'"
                      @click="responsePaneTab = 'body'"
                    >
                      {{ $t('debugDomain.responseResult') }}
                    </button>
                    <button
                      type="button"
                      class="pane-tab"
                      :class="{ active: responsePaneTab === 'schema' }"
                      :aria-pressed="responsePaneTab === 'schema'"
                      @click="responsePaneTab = 'schema'"
                    >
                      {{ $t('debugDomain.outputSchema') }}
                    </button>
                  </div>

                  <div class="pane-actions">
                    <span v-if="invokeStatus !== 'idle'" class="status-pill" :class="invokeStatus">
                      <clock-circle-outlined />
                      {{
                        invokeStatus === 'success'
                          ? $t('debugDomain.statusSuccess')
                          : $t('debugDomain.statusFailed')
                      }}
                      · {{ elapsedMs }}ms
                    </span>
                    <button
                      v-if="responsePaneTab === 'body' && responseValue"
                      type="button"
                      class="text-action"
                      @click="copyResponse"
                    >
                      <copy-outlined />
                      {{ $t('copy') }}
                    </button>
                  </div>
                </div>

                <div v-if="invocationInfo" class="invocation-info">
                  <span v-if="invocationInfo.nativeIdl">
                    {{ t('debugDomain.nativeIdl', { mode: invocationInfo.generic }) }}
                  </span>
                  <span v-else
                    >{{ t('debugDomain.mode') }} · generic={{ invocationInfo.generic }}</span
                  >
                  <span v-if="invocationInfo.protocol">protocol={{ invocationInfo.protocol }}</span>
                  <span v-if="invocationInfo.serialization"
                    >serialization={{ invocationInfo.serialization }}</span
                  >
                </div>
                <div v-show="responsePaneTab === 'body'" class="editor-body">
                  <a-spin :spinning="loadingInvoke">
                    <div
                      v-show="invokeStatus === 'idle' && !responseValue && !loadingInvoke"
                      class="response-placeholder"
                    >
                      <span class="placeholder-title">{{ $t('debugDomain.notInvokedYet') }}</span>
                      <span class="placeholder-desc">
                        {{ $t('debugDomain.notInvokedHint') }}
                      </span>
                    </div>
                    <div v-show="!(invokeStatus === 'idle' && !responseValue && !loadingInvoke)">
                      <monaco-editor
                        v-model="responseValue"
                        :editor-id="`responseEditor-${activeKey}`"
                        height="360px"
                        :readonly="true"
                        class="monaco-container"
                      />
                    </div>
                  </a-spin>
                </div>

                <div v-show="responsePaneTab === 'schema'" class="schema-body">
                  <a-tree
                    v-if="outputParamType.length > 0"
                    block-node
                    :tree-data="outputParamType"
                    default-expand-all
                  />
                  <div v-else class="pane-empty-hint">{{ $t('debugDomain.noOutputParams') }}</div>
                </div>
              </div>
            </div>
          </a-spin>
        </div>
      </div>
    </a-spin>

    <!-- Attachments Modal -->
    <a-modal
      v-model:open="attachmentsModalOpen"
      :title="$t('debugDomain.attachmentsTitle')"
      @ok="attachmentsModalOpen = false"
      @cancel="attachmentsModalOpen = false"
    >
      <div class="attachments-list">
        <div v-for="(item, idx) in attachmentsList" :key="idx" class="attachment-row">
          <a-input v-model:value="item.key" placeholder="Key" style="width: 45%" />
          <span class="kv-sep">:</span>
          <a-input v-model:value="item.value" placeholder="Value" style="width: 45%" />
          <a-button type="text" danger @click="removeAttachment(idx)">
            <template #icon><minus-circle-outlined /></template>
          </a-button>
        </div>
        <a-button type="dashed" block @click="addAttachment" style="margin-top: 8px">
          <plus-outlined /> {{ $t('add') }}
        </a-button>
      </div>
    </a-modal>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { copyText } from '@/utils/clipboard'
import MonacoEditor from '@/components/editor/MonacoEditor.vue'
import {
  CaretRightOutlined,
  ClockCircleOutlined,
  CopyOutlined,
  EditOutlined,
  MinusCircleOutlined,
  PlusOutlined
} from '@ant-design/icons-vue'
import { Empty, message } from 'ant-design-vue'
import { PRIMARY_COLOR } from '@/base/constants'
import {
  getServiceProviderInstancesAPI,
  getServiceMethodsAPI,
  getServiceMethodDetailAPI,
  serviceGenericInvokeAPI,
  type ServiceGenericMode
} from '@/api/service/service'
import { useMeshStore } from '@/stores/mesh'
import type { ProviderInstance } from '@/types/api'

defineOptions({
  name: 'ServiceDebugTab'
})

interface MethodSummary {
  methodName: string
  parameterTypes: string[]
  signature?: string
}

interface TypeDef {
  type: string
  properties: Record<string, string>
  items: string[]
  enums: string[]
}

interface ParameterDef {
  name: string
  type: string
}

interface MethodDetail {
  methodName: string
  signature?: string
  parameterTypes: string[]
  parameters: ParameterDef[]
  returnType: string
  types: TypeDef[]
}

const route = useRoute()
const { t } = useI18n()
const meshStore = useMeshStore()
const primaryColor = PRIMARY_COLOR
let detailRequestSeq = 0

const serviceName = computed(() => route.params.pathId as string)
const group = computed(() => (route.params.group as string) || '')
const version = computed(() => (route.params.version as string) || '')

const methodList = ref<MethodSummary[]>([])
const methodKeyword = ref('')
const loadingMethods = ref(false)
const providerInstances = ref<ProviderInstance[]>([])
const loadingProviders = ref(false)
const activeKey = ref('0')
const instanceName = ref('')

const currentMethodDetail = ref<MethodDetail | null>(null)
const loadingDetail = ref(false)
const loadingInvoke = ref(false)

const requestValue = ref('[]')
const responseValue = ref('')
const elapsedMs = ref(0)
const invokeStatus = ref<'idle' | 'success' | 'error'>('idle')

const requestPaneTab = ref<'body' | 'schema'>('body')
const responsePaneTab = ref<'body' | 'schema'>('body')

const timeout = ref(3000)
const generic = ref<ServiceGenericMode>('true')
const genericOptions = computed(() => [
  { value: 'true', label: 'Map (true)' },
  { value: 'gson', label: 'Gson' },
  { value: 'bean', label: 'Bean' },
  { value: 'protobuf-json', label: 'Protobuf JSON' },
  { value: 'false', label: t('debugDomain.directMode') }
])
const selectedProvider = computed(() =>
  providerInstances.value.find((instance) => instance.name === instanceName.value)
)
const providerHint = computed(() => {
  const declared = selectedProvider.value?.generic?.trim().toLowerCase()
  if (!declared) return t('debugDomain.modeUnknown')
  return declared === generic.value ? '' : t('debugDomain.modeMismatch')
})
const invocationInfo = ref<{
  generic: ServiceGenericMode
  nativeIdl?: boolean
  protocol?: string
  serialization?: string
} | null>(null)

const attachmentsModalOpen = ref(false)
const attachmentsList = ref<{ key: string; value: string }[]>([])

const isMeshSelected = computed(() => Boolean(meshStore.mesh))
const emptyDescription = computed(() => {
  if (!serviceName.value) {
    return t('debugDomain.noMethods')
  }
  if (!isMeshSelected.value) {
    return t('debugDomain.selectMeshFirst')
  }
  return t('debugDomain.noDebuggableMethods')
})
const attachmentCount = computed(() => attachmentsList.value.filter((a) => a.key).length)
const providerInstanceOptions = computed(() =>
  providerInstances.value.map((instance) => ({
    label: instance.name,
    value: instance.name
  }))
)

const filteredMethods = computed(() => {
  const kw = methodKeyword.value.trim().toLowerCase()
  return methodList.value
    .map((method, index) => ({ method, key: String(index) }))
    .filter(({ method }) => !kw || method.methodName.toLowerCase().includes(kw))
})

function shortType(type: string): string {
  const parts = type.split('.')
  return parts[parts.length - 1]
}

function buildTypeMap(types: TypeDef[]): Record<string, TypeDef> {
  const map: Record<string, TypeDef> = {}
  types?.forEach((t) => (map[t.type] = t))
  return map
}

function normalizeParameters(detail: MethodDetail): ParameterDef[] {
  const explicitParameters = (detail.parameters || [])
    .map((param, index) => ({
      name: param.name || `arg${index}`,
      type: param.type || detail.parameterTypes?.[index] || ''
    }))
    .filter((param) => Boolean(param.type))

  if (explicitParameters.length > 0) {
    return explicitParameters
  }

  return (detail.parameterTypes || []).map((type, index) => ({
    name: `arg${index}`,
    type
  }))
}

function buildParamNodes(
  params: ParameterDef[],
  typeMap: Record<string, TypeDef>,
  prefix = ''
): any[] {
  return (params || []).map((param, i) => {
    const key = `${prefix}${i}`
    const typeDef = typeMap[param.type]
    const label = `${param.name}: ${shortType(param.type)}`
    if (typeDef) {
      if (typeDef.enums?.length > 0) {
        return {
          title: `${label} [${typeDef.enums.join(' | ')}]`,
          key
        }
      }
      const propEntries = Object.entries(typeDef.properties || {})
      if (propEntries.length > 0) {
        return {
          title: label,
          key,
          children: propEntries.map(([k, v], ci) => ({
            title: `${k}: ${shortType(v)}`,
            key: `${key}-${ci}`
          }))
        }
      }
    }
    return { title: label, key }
  })
}

function buildReturnTypeNodes(returnType: string, typeMap: Record<string, TypeDef>): any[] {
  if (!returnType || returnType === 'void') return []
  const typeDef = typeMap[returnType]
  const label = shortType(returnType)
  if (typeDef) {
    if (typeDef.enums?.length > 0) {
      return [{ title: `${label} [${typeDef.enums.join(' | ')}]`, key: '0' }]
    }
    const propEntries = Object.entries(typeDef.properties || {})
    if (propEntries.length > 0) {
      return [
        {
          title: label,
          key: '0',
          children: propEntries.map(([k, v], ci) => ({
            title: `${k}: ${shortType(v)}`,
            key: `0-${ci}`
          }))
        }
      ]
    }
  }
  return [{ title: label, key: '0' }]
}

const enterParamType = computed(() => {
  if (!currentMethodDetail.value) return []
  const typeMap = buildTypeMap(currentMethodDetail.value.types)
  return buildParamNodes(normalizeParameters(currentMethodDetail.value), typeMap)
})

const outputParamType = computed(() => {
  if (!currentMethodDetail.value) return []
  const typeMap = buildTypeMap(currentMethodDetail.value.types)
  return buildReturnTypeNodes(currentMethodDetail.value.returnType, typeMap)
})

function generateDefaultValue(type: string, typeMap: Record<string, TypeDef>, depth = 0): any {
  if (depth > 5) return null
  const primitives: Record<string, any> = {
    'java.lang.String': '',
    String: '',
    int: 0,
    'java.lang.Integer': 0,
    long: 0,
    'java.lang.Long': 0,
    double: 0.0,
    'java.lang.Double': 0.0,
    float: 0.0,
    'java.lang.Float': 0.0,
    boolean: false,
    'java.lang.Boolean': false,
    short: 0,
    'java.lang.Short': 0,
    byte: 0,
    'java.lang.Byte': 0,
    char: 'a',
    'java.lang.Character': 'a'
  }
  if (type in primitives) return primitives[type]

  const typeDef = typeMap[type]
  if (!typeDef) return null
  if (typeDef.items?.length > 0) return []
  if (typeDef.enums?.length > 0) return typeDef.enums[0]
  const obj: Record<string, any> = {}
  Object.entries(typeDef.properties || {}).forEach(([k, v]) => {
    obj[k] = generateDefaultValue(v, typeMap, depth + 1)
  })
  return obj
}

function generateRequestTemplate(detail: MethodDetail): string {
  const typeMap = buildTypeMap(detail.types)
  const args = normalizeParameters(detail).map((p) => generateDefaultValue(p.type, typeMap))
  return JSON.stringify(args, null, 2)
}

function formatRequestJson() {
  try {
    const parsed = JSON.parse(requestValue.value)
    requestValue.value = JSON.stringify(parsed, null, 2)
  } catch {
    message.error(t('debugDomain.invalidRequestJson'))
  }
}

function resetRequestTemplate() {
  if (!currentMethodDetail.value) return
  requestValue.value = generateRequestTemplate(currentMethodDetail.value)
}

async function copyResponse() {
  if (!responseValue.value) return
  try {
    await copyText(responseValue.value)
    message.success(t('copySuccessfully'))
  } catch {
    message.error(t('overviewDomain.copyFailed'))
  }
}

function syncSelectedInstance() {
  if (providerInstances.value.length === 0) {
    instanceName.value = ''
    return
  }
  if (providerInstances.value.some((instance) => instance.name === instanceName.value)) {
    return
  }
  instanceName.value = providerInstances.value[0].name
}

async function loadProviderInstances() {
  if (!serviceName.value || !isMeshSelected.value) {
    providerInstances.value = []
    instanceName.value = ''
    return
  }
  loadingProviders.value = true
  try {
    const res = await getServiceProviderInstancesAPI({
      serviceName: serviceName.value,
      group: group.value || undefined,
      version: version.value || undefined
    })
    providerInstances.value = Array.isArray(res.data) ? res.data : []
    syncSelectedInstance()
  } finally {
    loadingProviders.value = false
  }
}

async function loadMethods() {
  if (!serviceName.value || !isMeshSelected.value) {
    methodList.value = []
    currentMethodDetail.value = null
    requestValue.value = '[]'
    return
  }
  loadingMethods.value = true
  try {
    const res = await getServiceMethodsAPI({
      serviceName: serviceName.value,
      group: group.value || undefined,
      version: version.value || undefined
    })
    methodList.value = res.data || []
    if (methodList.value.length > 0) {
      activeKey.value = '0'
      await loadMethodDetail(methodList.value[0])
    } else {
      currentMethodDetail.value = null
      requestValue.value = '[]'
    }
  } finally {
    loadingMethods.value = false
  }
}

async function loadMethodDetail(method: MethodSummary) {
  const reqSeq = ++detailRequestSeq
  loadingDetail.value = true
  currentMethodDetail.value = null
  responseValue.value = ''
  invocationInfo.value = null
  elapsedMs.value = 0
  invokeStatus.value = 'idle'
  requestPaneTab.value = 'body'
  responsePaneTab.value = 'body'
  try {
    const res = await getServiceMethodDetailAPI({
      serviceName: serviceName.value,
      methodName: method.methodName,
      group: group.value || undefined,
      version: version.value || undefined,
      signature: method.signature || undefined
    })
    if (reqSeq !== detailRequestSeq) {
      return
    }
    currentMethodDetail.value = res.data
    requestValue.value = generateRequestTemplate(res.data)
  } finally {
    if (reqSeq === detailRequestSeq) {
      loadingDetail.value = false
    }
  }
}

async function onTabChange(key: string) {
  if (key === activeKey.value && currentMethodDetail.value) {
    return
  }
  activeKey.value = key
  const index = Number(key)
  const method = methodList.value[index]
  if (method) {
    await loadMethodDetail(method)
  }
}

async function handleInvoke() {
  if (!currentMethodDetail.value) return
  responsePaneTab.value = 'body'
  invokeStatus.value = 'idle'
  elapsedMs.value = 0
  if (!meshStore.mesh) {
    message.warning(t('debugDomain.selectMeshFirst'))
    invokeStatus.value = 'error'
    responseValue.value = JSON.stringify(
      {
        error: 'missing_mesh',
        message: t('debugDomain.selectMeshFirst')
      },
      null,
      2
    )
    return
  }
  if (!instanceName.value) {
    message.warning(t('debugDomain.selectInstanceFirst'))
    invokeStatus.value = 'error'
    responseValue.value = JSON.stringify(
      {
        error: 'missing_instance',
        message: t('debugDomain.selectInstanceFirst')
      },
      null,
      2
    )
    return
  }
  let args: any[]
  try {
    args = JSON.parse(requestValue.value)
    if (!Array.isArray(args)) {
      args = [args]
    }
  } catch (error: any) {
    message.error(t('debugDomain.invalidRequestJson'))
    invokeStatus.value = 'error'
    responseValue.value = JSON.stringify(
      {
        error: 'invalid_request_json',
        message: error?.message || t('debugDomain.invalidRequestJson')
      },
      null,
      2
    )
    return
  }

  if (!genericOptions.value.some((option) => option.value === generic.value)) {
    message.error(t('debugDomain.invalidMode'))
    return
  }
  const requestedGeneric = generic.value
  const attachments: Record<string, string> = {}
  attachmentsList.value.forEach((a) => {
    if (a.key) attachments[a.key] = a.value
  })

  loadingInvoke.value = true
  responseValue.value = ''
  elapsedMs.value = 0
  const startedAt = performance.now()
  invocationInfo.value = { generic: requestedGeneric }
  try {
    const res = await serviceGenericInvokeAPI({
      mesh: meshStore.mesh,
      instanceName: instanceName.value,
      serviceName: serviceName.value,
      methodName: currentMethodDetail.value.methodName,
      signature: currentMethodDetail.value.signature,
      args,
      group: group.value || undefined,
      version: version.value || undefined,
      generic: requestedGeneric,
      timeoutMs: timeout.value > 0 ? timeout.value : undefined,
      attachments: Object.keys(attachments).length > 0 ? attachments : undefined
    })
    invokeStatus.value = 'success'
    if (res.data && typeof res.data === 'object') {
      invocationInfo.value = {
        generic: requestedGeneric,
        nativeIdl: res.data.nativeIdl,
        protocol: res.data.protocol,
        serialization: res.data.serialization
      }
      elapsedMs.value = res.data.elapsedMs ?? Math.round(performance.now() - startedAt)
      const rawResult = res.data.rawResult
      responseValue.value = rawResult === undefined ? 'null' : JSON.stringify(rawResult, null, 2)
    } else {
      elapsedMs.value = Math.round(performance.now() - startedAt)
      responseValue.value = res.data === undefined ? 'null' : JSON.stringify(res.data, null, 2)
    }
  } catch (e: any) {
    invocationInfo.value = {
      generic: requestedGeneric,
      nativeIdl: e?.data?.nativeIdl,
      protocol: e?.data?.protocol,
      serialization: e?.data?.serialization
    }
    invokeStatus.value = 'error'
    elapsedMs.value = e?.data?.elapsedMs ?? Math.round(performance.now() - startedAt)
    responseValue.value = JSON.stringify(e || { error: t('debugDomain.invokeFailed') }, null, 2)
  } finally {
    loadingInvoke.value = false
  }
}

function addAttachment() {
  attachmentsList.value.push({ key: '', value: '' })
}

function removeAttachment(idx: number) {
  attachmentsList.value.splice(idx, 1)
}

async function loadPageData() {
  responseValue.value = ''
  invokeStatus.value = 'idle'
  invocationInfo.value = null
  if (!isMeshSelected.value) {
    return
  }
  try {
    await Promise.all([loadProviderInstances(), loadMethods()])
  } catch (error) {
    console.error('load debug page data failed', error)
  }
}

watch(
  [serviceName, group, version, () => meshStore.mesh],
  () => {
    methodList.value = []
    methodKeyword.value = ''
    providerInstances.value = []
    currentMethodDetail.value = null
    instanceName.value = ''
    requestValue.value = '[]'
    responseValue.value = ''
    invocationInfo.value = null
    elapsedMs.value = 0
    invokeStatus.value = 'idle'
    void loadPageData()
  },
  { immediate: true }
)
</script>

<style lang="less" scoped>
.service-debug-workbench {
  background: #ffffff;
  border: 1px solid #eef0f4;
  border-radius: 10px;
  overflow: hidden;
}

.workbench-empty {
  padding: 56px 20px;
}

.workbench-layout {
  display: flex;
  min-height: 480px;
}

.method-sidebar {
  width: 224px;
  flex-shrink: 0;
  background: #fafbfc;
  border-right: 1px solid #eef0f4;
  display: flex;
  flex-direction: column;
}

.sidebar-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 14px 16px 12px;
  border-bottom: 1px solid #eef0f4;
}

.sidebar-title {
  font-size: 13.5px;
  font-weight: 600;
  color: #1f2937;
}

.method-count {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 22px;
  height: 18px;
  padding: 0 6px;
  border-radius: 999px;
  background: #e2e8f0;
  color: #475569;
  font-size: 11.5px;
  font-variant-numeric: tabular-nums;
}

.sidebar-search {
  padding: 10px 12px 4px;
}

.method-empty-hint {
  padding: 20px 14px;
  text-align: center;
  font-size: 12.5px;
  color: #94a3b8;
}

.method-list {
  list-style: none;
  margin: 0;
  padding: 8px;
  flex: 1;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.method-item {
  width: 100%;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 9px 12px;
  border: none;
  border-radius: 6px;
  background: transparent;
  color: #334155;
  font-size: 13.5px;
  text-align: left;
  cursor: pointer;
  transition:
    background-color 0.15s ease,
    color 0.15s ease;

  &:hover {
    background: #f1f5f9;
    color: #0f172a;
  }

  &:focus-visible {
    outline: 2px solid v-bind('primaryColor');
    outline-offset: -1px;
  }

  &.active {
    background: color-mix(in srgb, v-bind('primaryColor') 12%, #ffffff);
    color: v-bind('primaryColor');
    font-weight: 600;

    .method-args-badge {
      background: rgba(255, 255, 255, 0.75);
      color: v-bind('primaryColor');
    }
  }
}

.method-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.method-args-badge {
  flex-shrink: 0;
  padding: 1px 6px;
  border-radius: 4px;
  background: #edf2f7;
  color: #64748b;
  font-size: 11px;
  font-weight: 500;
  font-variant-numeric: tabular-nums;
}

.workbench-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}

.execution-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 12px;
  padding: 12px 16px;
  background: #fafbfc;
  border-bottom: 1px solid #eef0f4;
}

.provider-info,
.invocation-info {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 14px;
  font-size: 12px;
  color: #475569;
  overflow-wrap: anywhere;
}

.provider-info {
  flex-basis: 100%;
}

.invocation-info {
  padding: 8px 12px;
}

.toolbar-instance {
  display: flex;
  align-items: center;
  gap: 10px;
  flex: 1;
  min-width: 240px;
}

.toolbar-label {
  flex-shrink: 0;
  font-size: 13px;
  font-weight: 500;
  color: #475569;
}

.instance-select {
  flex: 1;
  min-width: 180px;
}

.toolbar-controls {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
}

.timeout-control {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.timeout-input {
  width: 92px;
}

.unit-text {
  font-size: 12.5px;
  color: #64748b;
}

.attachments-btn {
  &.has-items {
    border-color: v-bind('primaryColor');
    color: v-bind('primaryColor');
  }
}

.invoke-btn {
  min-width: 108px;
  font-weight: 500;
}

.panes-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 16px;
  padding: 16px;
}

.io-pane {
  display: flex;
  flex-direction: column;
  border: 1px solid #e5e7eb;
  border-radius: 8px;
  background: #ffffff;
  overflow: hidden;
  min-width: 0;
}

.pane-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
  row-gap: 6px;
  padding: 6px 12px;
  min-height: 40px;
  background: #fafbfc;
  border-bottom: 1px solid #eef0f4;
}

.pane-tabs {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.pane-tab {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 4px 10px;
  border: 1px solid transparent;
  border-radius: 6px;
  background: transparent;
  color: #475569;
  font-size: 13px;
  font-weight: 500;
  cursor: pointer;
  transition:
    background-color 0.15s ease,
    color 0.15s ease,
    border-color 0.15s ease;

  &:hover {
    background: #f1f5f9;
    color: #0f172a;
  }

  &.active {
    background: #ffffff;
    color: v-bind('primaryColor');
    border-color: #dbe3ea;
  }
}

.format-pill,
.count-pill {
  padding: 0 5px;
  border-radius: 4px;
  background: #e2e8f0;
  color: #475569;
  font-size: 11px;
  line-height: 17px;
  font-variant-numeric: tabular-nums;
}

.pane-tab.active .format-pill,
.pane-tab.active .count-pill {
  background: #e6f7f3;
  color: v-bind('primaryColor');
}

.pane-actions {
  display: inline-flex;
  align-items: center;
  gap: 10px;
}

.text-action {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 6px;
  border: none;
  border-radius: 4px;
  background: transparent;
  color: #64748b;
  font-size: 12.5px;
  cursor: pointer;
  transition:
    background-color 0.15s ease,
    color 0.15s ease;

  &:hover:not(:disabled) {
    background: #f1f5f9;
    color: #0f172a;
  }

  &:disabled {
    opacity: 0.45;
    cursor: not-allowed;
  }
}

.status-pill {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 2px 8px;
  border-radius: 999px;
  font-size: 12px;
  font-weight: 500;
  font-variant-numeric: tabular-nums;

  &.success {
    background: color-mix(in srgb, v-bind('primaryColor') 12%, #ffffff);
    color: v-bind('primaryColor');
  }

  &.error {
    background: #fef2f2;
    color: #dc2626;
  }
}

.editor-body {
  height: 360px;
  background: #ffffff;
}

.monaco-container {
  padding-top: 4px;
}

.response-placeholder {
  height: 360px;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 6px;
  padding: 24px;
  text-align: center;
  background: #fcfcfd;

  .placeholder-title {
    font-size: 14px;
    font-weight: 500;
    color: #475569;
  }

  .placeholder-desc {
    font-size: 12.5px;
    color: #94a3b8;
    max-width: 300px;
    line-height: 1.5;
  }
}

.schema-body {
  height: 360px;
  padding: 12px 14px;
  overflow: auto;
  background: #ffffff;

  :deep(.ant-tree) {
    background: transparent;
    font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
    font-size: 12.5px;

    .ant-tree-treenode {
      padding: 3px 0;
    }
  }
}

.pane-empty-hint {
  height: 100%;
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 13px;
  color: #94a3b8;
}

.attachments-list {
  .attachment-row {
    display: flex;
    align-items: center;
    gap: 8px;
    margin-bottom: 8px;

    .kv-sep {
      color: rgba(0, 0, 0, 0.45);
    }
  }
}

@media (max-width: 1024px) {
  .panes-grid {
    grid-template-columns: 1fr;
  }
}

@media (max-width: 768px) {
  .workbench-layout {
    flex-direction: column;
  }

  .method-sidebar {
    width: 100%;
    border-right: none;
    border-bottom: 1px solid #eef0f4;
  }

  .method-empty-hint {
    padding: 20px 14px;
    text-align: center;
    font-size: 12.5px;
    color: #94a3b8;
  }

  .method-list {
    max-height: 160px;
  }
}
</style>
