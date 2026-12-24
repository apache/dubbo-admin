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
  <RuleHistoryDrawer
    v-model:open="openProxy"
    :title="title"
    :items="items"
    :latest-recorded-version-no="latestRecordedVersionNo"
    :loading="loading"
    :error="historyError"
    @view-json="openVersionJson"
    @diff-current="openVersionDiff"
    @rollback="openRollbackConfirm"
    @reload="loadHistory()"
  />

  <a-modal
    v-model:open="versionJsonOpen"
    :title="t('ruleVersionDomain.versionJson')"
    width="min(94vw, 900px)"
    :footer="null"
  >
    <div class="da-editor-pane">
      <div class="da-editor-pane-header">
        <span class="da-editor-lang-badge">JSON</span>
      </div>
      <MonacoEditor
        v-model:modelValue="versionJson"
        editor-id="rule-history-json-editor"
        language="json"
        theme="vs-dark"
        height="500px"
        :readonly="true"
      />
    </div>
  </a-modal>

  <a-modal
    v-model:open="versionDiffOpen"
    :title="t('ruleVersionDomain.versionDiff')"
    width="min(96vw, 1140px)"
    :footer="null"
  >
    <div class="diff-toolbar">
      <div class="diff-toolbar-group">
        <button
          type="button"
          class="diff-pill"
          :class="{ active: diffAgainst === 'current' }"
          :aria-pressed="diffAgainst === 'current'"
          @click="switchDiffAgainst('current')"
        >
          {{ t('ruleVersionDomain.diffCurrent') }}
        </button>
        <a-tooltip :title="!hasPreviousVersion ? t('ruleVersionDomain.noPreviousVersion') : ''">
          <button
            type="button"
            class="diff-pill"
            :class="{ active: diffAgainst === 'previous' }"
            :aria-pressed="diffAgainst === 'previous'"
            :disabled="!hasPreviousVersion"
            @click="switchDiffAgainst('previous')"
          >
            {{ t('ruleVersionDomain.diffPrevious') }}
          </button>
        </a-tooltip>
      </div>

      <div class="diff-toolbar-right">
        <div class="diff-toolbar-group">
          <button
            type="button"
            class="diff-pill"
            :class="{ active: diffFormat === 'yaml' }"
            :aria-pressed="diffFormat === 'yaml'"
            @click="diffFormat = 'yaml'"
          >
            {{ t('ruleVersionDomain.formatYaml') }}
          </button>
          <button
            type="button"
            class="diff-pill"
            :class="{ active: diffFormat === 'json' }"
            :aria-pressed="diffFormat === 'json'"
            @click="diffFormat = 'json'"
          >
            {{ t('ruleVersionDomain.formatJson') }}
          </button>
        </div>

        <div class="diff-toolbar-group">
          <button
            type="button"
            class="diff-pill"
            :class="{ active: diffSideBySide }"
            :aria-pressed="diffSideBySide"
            @click="diffSideBySide = true"
          >
            {{ t('ruleVersionDomain.layoutSideBySide') }}
          </button>
          <button
            type="button"
            class="diff-pill"
            :class="{ active: !diffSideBySide }"
            :aria-pressed="!diffSideBySide"
            @click="diffSideBySide = false"
          >
            {{ t('ruleVersionDomain.layoutInline') }}
          </button>
        </div>
      </div>
    </div>

    <div class="version-diff-labels" :class="{ inline: !diffSideBySide }">
      <span class="diff-side-label">{{ versionDiffLeftLabel }}</span>
      <span class="diff-side-label">{{ versionDiffRightLabel }}</span>
    </div>
    <RuleDiffEditor
      :original="formattedDiffLeft"
      :modified="formattedDiffRight"
      :language="diffFormat"
      :render-side-by-side="diffSideBySide"
      height="520px"
    />
  </a-modal>

  <a-modal
    v-model:open="rollbackConfirmOpen"
    :title="t('ruleVersionDomain.rollbackConfirmTitle')"
    width="min(92vw, 680px)"
    @ok="handleRollbackConfirm"
    :confirmLoading="rollbackLoading"
    :closable="!rollbackLoading"
    :mask-closable="!rollbackLoading"
    :keyboard="!rollbackLoading"
    :cancel-button-props="{ disabled: rollbackLoading }"
  >
    <div v-if="rollbackTarget" class="rollback-summary da-panel">
      <div class="da-kv-grid">
        <div class="da-kv-item">
          <span class="da-kv-key">{{ t('ruleVersionDomain.targetVersion') }}</span>
          <span class="da-kv-val da-mono">v{{ rollbackTarget.versionNo }}</span>
        </div>
        <div class="da-kv-item">
          <span class="da-kv-key">{{ t('ruleVersionDomain.latestRecordedVersion') }}</span>
          <span class="da-kv-val da-mono">
            {{
              latestRecordedVersionNo ? `v${latestRecordedVersionNo}` : t('ruleVersionDomain.none')
            }}
          </span>
        </div>
        <div class="da-kv-item">
          <span class="da-kv-key">{{ t('ruleVersionDomain.source') }}</span>
          <span class="da-kv-val">{{ sourceLabel(rollbackTarget.source) }}</span>
        </div>
        <div class="da-kv-item">
          <span class="da-kv-key">{{ t('ruleVersionDomain.author') }}</span>
          <span class="da-kv-val">{{ authorLabel(rollbackTarget.author) }}</span>
        </div>
        <div class="da-kv-item is-full">
          <span class="da-kv-key">{{ t('ruleVersionDomain.createdAt') }}</span>
          <span class="da-kv-val da-tabular">{{ createdAtLabel(rollbackTarget.createdAt) }}</span>
        </div>
      </div>
    </div>
    <a-typography-text type="secondary" class="rollback-hint">
      {{ t('ruleVersionDomain.rollbackAppendHint') }}
    </a-typography-text>
    <a-form layout="vertical">
      <a-form-item :label="t('ruleVersionDomain.rollbackReason')" required>
        <a-textarea
          v-model:value="rollbackReason"
          :placeholder="t('ruleVersionDomain.rollbackReasonPlaceholder')"
          :rows="3"
          :maxlength="1024"
        />
      </a-form-item>
    </a-form>
  </a-modal>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { useI18n } from 'vue-i18n'
import yaml from 'js-yaml'
import MonacoEditor from '@/components/editor/MonacoEditor.vue'
import { HTTP_STATUS } from '@/base/http/constants'
import {
  diffRuleVersionAPI,
  listRuleVersionsAPI,
  rollbackRuleVersionAPI,
  type RuleVersion,
  type TrafficRuleKind
} from '@/api/service/traffic'
import RuleHistoryDrawer from './RuleHistoryDrawer.vue'
import RuleDiffEditor from './RuleDiffEditor.vue'
import {
  latestRecordedStateFromList,
  formatRuleSpec,
  isLatestRecordedHistoryRequest,
  versionDiffLabel
} from './ruleVersion'
import dayjs from 'dayjs'

const props = defineProps<{
  open: boolean
  kind: TrafficRuleKind
  ruleName: string
  title: string
}>()

const emit = defineEmits<{
  (e: 'update:open', value: boolean): void
  (e: 'latest-recorded-version-no-change', value: number | undefined): void
  (e: 'rollback-success', versionNo?: number): void
}>()

const { t } = useI18n()

const openProxy = computed({
  get: () => props.open,
  set: (value: boolean) => emit('update:open', value)
})

const items = ref<RuleVersion[]>([])
const latestRecordedVersionNo = ref<number | undefined>(undefined)
const loading = ref(false)
const historyError = ref('')
const versionJsonOpen = ref(false)
const versionJson = ref('')
const versionDiffOpen = ref(false)
const versionDiffLeft = ref('')
const versionDiffRight = ref('')
const versionDiffLeftLabel = ref(t('ruleVersionDomain.targetVersion'))
const versionDiffRightLabel = ref(t('ruleVersionDomain.currentRule'))
const activeDiffItem = ref<RuleVersion | null>(null)
const diffAgainst = ref<'current' | 'previous'>('current')
const requestedDiffAgainst = ref<'current' | 'previous' | null>(null)
const diffFormat = ref<'yaml' | 'json'>('yaml')
const diffSideBySide = ref(typeof window === 'undefined' ? true : window.innerWidth >= 960)
const rollbackConfirmOpen = ref(false)
const rollbackTarget = ref<RuleVersion | null>(null)
const rollbackReason = ref('')
const rollbackLoading = ref(false)
let requestSeq = 0
let diffSeq = 0
let rollbackSeq = 0
let disposed = false

const hasPreviousVersion = computed(
  () =>
    activeDiffItem.value != null &&
    items.value.some((v) => v.versionNo < activeDiffItem.value!.versionNo)
)

const formatSpecForView = (raw: string, format: 'yaml' | 'json') => {
  if (!raw) return ''
  if (format === 'json') return raw
  try {
    const parsed = JSON.parse(raw)
    return yaml.dump(parsed)
  } catch {
    return raw
  }
}

const formattedDiffLeft = computed(() => formatSpecForView(versionDiffLeft.value, diffFormat.value))
const formattedDiffRight = computed(() =>
  formatSpecForView(versionDiffRight.value, diffFormat.value)
)

const sourceLabels: Record<string, string> = {
  ADMIN: 'ruleVersionDomain.sourceAdmin',
  UPSTREAM: 'ruleVersionDomain.sourceUpstream',
  BOOTSTRAP: 'ruleVersionDomain.sourceBootstrap',
  ROLLBACK: 'ruleVersionDomain.sourceRollback'
}

const sourceLabel = (source: string) => (sourceLabels[source] ? t(sourceLabels[source]) : source)
const authorLabel = (author: string) => author.replace(/^system:/, '')
const createdAtLabel = (createdAt: string) => dayjs(createdAt).format('YYYY/M/D HH:mm:ss')

type OperationToken = {
  seq: number
  open: boolean
  kind: TrafficRuleKind
  ruleName: string
  targetVersionNo?: number
}

const nextRollbackToken = (targetVersionNo: number): OperationToken => ({
  seq: ++rollbackSeq,
  open: props.open,
  kind: props.kind,
  ruleName: props.ruleName,
  targetVersionNo
})

// A committed rollback write belongs to (kind, ruleName), not the drawer's
// open state, so closing the drawer mid-request still clears loading, refreshes
// the parent view, and invalidates stale diffs for the same rule.
const isSameRuleRollback = (token: OperationToken) =>
  !disposed &&
  token.seq === rollbackSeq &&
  token.kind === props.kind &&
  token.ruleName === props.ruleName

async function loadHistory(failureMessage?: string) {
  // Loading alone cannot distinguish an older request from a newer one. The
  // sequence guard lets the newest rule/open state own the history snapshot.
  const seq = ++requestSeq
  const kind = props.kind
  const ruleName = props.ruleName
  historyError.value = ''
  if (!props.open || !ruleName || ruleName === '_tmp') {
    items.value = []
    latestRecordedVersionNo.value = undefined
    emit('latest-recorded-version-no-change', undefined)
    return
  }

  loading.value = true
  try {
    const res = await listRuleVersionsAPI(kind, ruleName)
    if (!isLatestRecordedHistoryRequest(seq, requestSeq, disposed)) {
      return
    }
    if (res?.code === HTTP_STATUS.SUCCESS) {
      items.value = res.data?.items || []
      const latestRecorded = latestRecordedStateFromList(res.data)
      latestRecordedVersionNo.value = latestRecorded.versionNo
      emit('latest-recorded-version-no-change', latestRecordedVersionNo.value)
    }
  } catch (e: any) {
    if (!isLatestRecordedHistoryRequest(seq, requestSeq, disposed)) {
      return
    }
    const errText = failureMessage || e?.message || t('ruleVersionDomain.historyLoadFailed')
    historyError.value = errText
    if (failureMessage) {
      message.warning(errText)
    } else {
      message.error(errText)
    }
  } finally {
    if (isLatestRecordedHistoryRequest(seq, requestSeq, disposed)) {
      loading.value = false
    }
  }
}

const openVersionJson = (item: RuleVersion) => {
  versionJson.value = formatRuleSpec(item.specJson)
  versionJsonOpen.value = true
}

const nextDiffToken = (targetVersionNo: number): OperationToken => ({
  seq: ++diffSeq,
  open: props.open,
  kind: props.kind,
  ruleName: props.ruleName,
  targetVersionNo
})

const isLatestDiffOperation = (token: OperationToken, requireOpenModal: boolean) =>
  !disposed &&
  token.seq === diffSeq &&
  token.open &&
  props.open &&
  token.kind === props.kind &&
  token.ruleName === props.ruleName &&
  activeDiffItem.value?.versionNo === token.targetVersionNo &&
  (!requireOpenModal || versionDiffOpen.value)

const loadVersionDiff = async (
  item: RuleVersion,
  against: 'current' | 'previous',
  openModal: boolean
) => {
  requestedDiffAgainst.value = against
  const token = nextDiffToken(item.versionNo)
  try {
    const res =
      against === 'current'
        ? await diffRuleVersionAPI(token.kind, token.ruleName, item.versionNo)
        : await diffRuleVersionAPI(token.kind, token.ruleName, item.versionNo, against)
    if (!isLatestDiffOperation(token, !openModal)) {
      return
    }
    if (res?.code === HTTP_STATUS.SUCCESS) {
      if (against === 'previous') {
        // Backend returns left=target, right=previous for against='previous';
        // swap so diff reads chronologically from previous -> target.
        versionDiffLeft.value = formatRuleSpec(res.data.right.specJson)
        versionDiffRight.value = formatRuleSpec(res.data.left.specJson)
        versionDiffLeftLabel.value = versionDiffLabel(
          t('ruleVersionDomain.previousVersion'),
          res.data.right?.versionNo
        )
        versionDiffRightLabel.value = versionDiffLabel(
          t('ruleVersionDomain.targetVersion'),
          res.data.left?.versionNo
        )
      } else {
        versionDiffLeft.value = formatRuleSpec(res.data.left.specJson)
        versionDiffRight.value = formatRuleSpec(res.data.right.specJson)
        versionDiffLeftLabel.value = versionDiffLabel(
          t('ruleVersionDomain.targetVersion'),
          res.data.left?.versionNo
        )
        versionDiffRightLabel.value = versionDiffLabel(
          t('ruleVersionDomain.currentRule'),
          res.data.right?.versionNo
        )
      }
      diffAgainst.value = against
      requestedDiffAgainst.value = null
      if (openModal) {
        versionDiffOpen.value = true
      }
    } else {
      requestedDiffAgainst.value = null
    }
  } catch (e: any) {
    if (isLatestDiffOperation(token, !openModal)) {
      requestedDiffAgainst.value = null
      message.error(e?.message || t('ruleVersionDomain.diffFailed'))
    }
  }
}

const openVersionDiff = async (item: RuleVersion) => {
  if (rollbackLoading.value) return
  activeDiffItem.value = item
  await loadVersionDiff(item, 'current', true)
}

const switchDiffAgainst = async (target: 'current' | 'previous') => {
  if (rollbackLoading.value || !activeDiffItem.value) return
  if (target === 'previous' && !hasPreviousVersion.value) return
  if (target === diffAgainst.value) {
    // Cancel any in-flight switch back to the already-displayed target.
    if (requestedDiffAgainst.value !== null) {
      diffSeq++
      requestedDiffAgainst.value = null
    }
    return
  }
  if (requestedDiffAgainst.value === target) return
  await loadVersionDiff(activeDiffItem.value, target, false)
}

const openRollbackConfirm = (item: RuleVersion) => {
  if (rollbackLoading.value) return
  diffSeq++
  requestedDiffAgainst.value = null
  rollbackTarget.value = item
  rollbackReason.value = ''
  rollbackConfirmOpen.value = true
}

const handleRollbackConfirm = async () => {
  if (!rollbackTarget.value || rollbackLoading.value) return
  if (!rollbackReason.value.trim()) {
    message.warning(t('ruleVersionDomain.rollbackReasonRequired'))
    return
  }

  const target = rollbackTarget.value
  const token = nextRollbackToken(target.versionNo)
  diffSeq++
  requestedDiffAgainst.value = null
  rollbackLoading.value = true
  let rollbackSucceeded = false
  try {
    const res = await rollbackRuleVersionAPI(
      token.kind,
      token.ruleName,
      target.versionNo,
      rollbackReason.value
    )
    if (!isSameRuleRollback(token)) {
      return
    }
    if (res?.code === HTTP_STATUS.SUCCESS) {
      rollbackSucceeded = true
      const versionNo = res.data?.versionNo
      diffSeq++
      requestedDiffAgainst.value = null
      versionDiffOpen.value = false
      if (typeof versionNo === 'number') {
        latestRecordedVersionNo.value = versionNo
        emit('latest-recorded-version-no-change', versionNo)
      }
      message.success(
        versionNo
          ? t('ruleVersionDomain.rollbackSuccessWithVersion', { versionNo })
          : t('ruleVersionDomain.rollbackSuccess')
      )
      rollbackConfirmOpen.value = false
      emit('rollback-success', versionNo)
    }
  } catch (e: any) {
    if (!isSameRuleRollback(token)) {
      return
    }
    message.error(e?.message || t('ruleVersionDomain.rollbackFailed'))
  } finally {
    if (isSameRuleRollback(token)) {
      rollbackLoading.value = false
    }
  }

  if (rollbackSucceeded && isSameRuleRollback(token) && props.open) {
    await loadHistory(t('ruleVersionDomain.rollbackHistoryRefreshFailed'))
  }
}

watch(versionDiffOpen, (open) => {
  if (!open) {
    diffSeq++
    requestedDiffAgainst.value = null
  }
})

watch(
  () => [props.kind, props.ruleName] as const,
  () => {
    rollbackSeq++
    rollbackLoading.value = false
    rollbackConfirmOpen.value = false
    historyError.value = ''
  }
)

watch(
  () => [props.open, props.kind, props.ruleName] as const,
  ([open]) => {
    if (open) {
      void loadHistory()
    } else {
      // Closing the drawer invalidates in-flight history and diff reads so they
      // cannot update a later open cycle, while an already-submitted rollback
      // write still finishes cleanly for the same rule.
      requestSeq++
      diffSeq++
      requestedDiffAgainst.value = null
      historyError.value = ''
      loading.value = false
    }
  },
  { immediate: true }
)

onBeforeUnmount(() => {
  disposed = true
  requestSeq++
  diffSeq++
  rollbackSeq++
  requestedDiffAgainst.value = null
})
</script>

<style scoped lang="less">
.diff-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 10px;
  margin-bottom: 10px;
}

.diff-toolbar-right {
  display: inline-flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}

.diff-toolbar-group {
  display: inline-flex;
  align-items: center;
  padding: 2px;
  border-radius: var(--da-radius-sm);
  background: var(--da-bg-hover);
  gap: 2px;
}

.diff-pill {
  border: none;
  border-radius: 4px;
  background: transparent;
  color: var(--da-text-secondary);
  font-size: 12px;
  font-weight: 500;
  padding: 3px 10px;
  line-height: 18px;
  cursor: pointer;
  transition:
    background-color var(--da-duration-fast) ease,
    color var(--da-duration-fast) ease;

  &:hover:not(.active):not(:disabled) {
    color: var(--da-text-primary);
  }

  &:disabled {
    opacity: 0.45;
    cursor: not-allowed;
  }

  &.active {
    background: var(--da-bg-surface);
    color: var(--da-primary);
    font-weight: 600;
    box-shadow: 0 1px 2px rgba(15, 23, 42, 0.08);
  }
}

.version-diff-labels {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 12px;
  margin-bottom: 8px;
  padding: 7px 12px;
  border-radius: var(--da-radius-sm);
  background: var(--da-bg-subtle);
  border: 1px solid var(--da-border-subtle);
  color: var(--da-text-secondary);
  font-size: 12.5px;
  font-weight: 500;

  &.inline {
    grid-template-columns: 1fr;
    gap: 4px;
  }
}

.diff-side-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.rollback-summary {
  margin-bottom: 14px;
}

.rollback-hint {
  display: block;
  margin: 0 0 14px;
  font-size: 13px;
}
</style>
