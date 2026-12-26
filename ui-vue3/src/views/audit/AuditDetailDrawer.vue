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
  <a-drawer open placement="right" width="min(94vw, 820px)" @close="$emit('close')">
    <template #title
      ><div ref="title" tabindex="-1" class="drawer-title">
        {{ t('operationAuditDomain.detail') }}
        <span class="da-status-badge" :class="statusClass(record.status)">{{
          statusLabel(record.status)
        }}</span>
      </div></template
    >
    <a-skeleton v-if="loading" active />
    <a-alert
      v-else-if="errorKey"
      type="error"
      show-icon
      :message="t('operationAuditDomain.' + errorKey)"
    >
      <template #action
        ><a-button size="small" @click="retry">{{
          t('operationAuditDomain.retry')
        }}</a-button></template
      >
    </a-alert>
    <template v-else-if="detail">
      <a-alert
        v-if="detail.errorMessage"
        type="error"
        show-icon
        class="detail-section"
        :message="t('operationAuditDomain.failureReason')"
        :description="detail.errorMessage"
      />
      <section class="detail-section da-panel">
        <h3 class="da-panel-header da-panel-title">{{ t('operationAuditDomain.metadata') }}</h3>
        <div class="da-kv-grid metadata-grid">
          <div
            v-for="[key, value] in metadata"
            :key="key"
            class="da-kv-item"
            :class="{ 'is-full': ['requestID', 'resourceName', 'id', 'clientIP'].includes(key) }"
          >
            <span class="da-kv-key">{{ t('operationAuditDomain.' + key) }}</span>
            <span
              class="da-kv-val da-tabular"
              :class="{
                'da-mono': [
                  'requestID',
                  'resourceName',
                  'clientIP',
                  'actor',
                  'mesh',
                  'id'
                ].includes(key)
              }"
              >{{ value || '—' }}</span
            >
          </div>
        </div>
      </section>
      <section class="da-editor-pane">
        <div class="da-editor-pane-header">
          <h3 class="da-panel-title">
            {{
              t(
                'operationAuditDomain.' +
                  (detail.action === 'invoke'
                    ? 'invocation'
                    : before && after
                      ? 'snapshots'
                      : before
                        ? 'before'
                        : after
                          ? 'after'
                          : 'snapshots')
              )
            }}
          </h3>
          <a-radio-group
            v-if="before && after"
            v-model:value="split"
            size="small"
            :aria-label="t('operationAuditDomain.layout')"
          >
            <a-radio-button :value="true">{{
              t('ruleVersionDomain.layoutSideBySide')
            }}</a-radio-button>
            <a-radio-button :value="false">{{
              t('ruleVersionDomain.layoutInline')
            }}</a-radio-button>
          </a-radio-group>
        </div>
        <p v-if="detail.action === 'invoke' && after" class="hint">
          {{ t('operationAuditDomain.masked') }}
        </p>
        <p v-if="before?.truncated || after?.truncated" class="hint">
          {{ t('operationAuditDomain.truncated') }}
        </p>
        <p v-if="before?.redacted || after?.redacted" class="hint">
          {{ t('operationAuditDomain.redacted') }}
        </p>
        <template v-if="before && after">
          <div class="diff-labels" :class="{ inline: !split }">
            <span>− {{ t('operationAuditDomain.before') }}</span
            ><span>+ {{ t('operationAuditDomain.after') }}</span>
          </div>
          <RuleDiffEditor
            :original="before.source"
            :modified="after.source"
            :language="before.json && after.json ? 'json' : 'plaintext'"
            :render-side-by-side="split"
            height="min(36vh, 320px)"
          />
        </template>
        <pre v-else-if="before || after" class="snapshot-content">{{
          (before || after)?.source
        }}</pre>
        <p v-else class="hint">{{ t('operationAuditDomain.noSnapshots') }}</p>
      </section>
    </template></a-drawer
  >
</template>
<script setup lang="ts">
import { computed, ref, defineAsyncComponent, onMounted, onBeforeUnmount } from 'vue'
import { useI18n } from 'vue-i18n'
import { getAuditLogAPI, type AuditSummary, type AuditEvent } from '@/api/service/audit'
import { formattedDate } from '@/utils/DateUtil'
import { parseSnapshot, auditError, displayActor } from './auditQuery'
import { useAuditLabels, statusClass } from './labels'
const RuleDiffEditor = defineAsyncComponent(
  () => import('@/views/traffic/_shared/RuleDiffEditor.vue')
)
const props = defineProps<{ record: AuditSummary }>()
defineEmits<{ close: [] }>()
const { t } = useI18n()
const { label, statusLabel } = useAuditLabels()
const detail = ref<AuditEvent>()
const title = ref<HTMLElement>()
const loading = ref(true)
const errorKey = ref('')
const split = ref(window.innerWidth > 960)
function resize() {
  split.value = window.innerWidth > 960
}
const before = computed(() => parseSnapshot(detail.value?.beforeSnapshot))
const after = computed(() => parseSnapshot(detail.value?.afterSnapshot))
const metadata = computed(() => {
  const d = detail.value
  if (!d) return []
  return [
    ['time', formattedDate(d.timestamp)],
    ['duration', d.durationMs + ' ms'],
    [
      'actor',
      d.actorName && d.actorName !== d.actor ? displayActor(d) + ' (' + d.actor + ')' : d.actor
    ],
    ['actorType', d.actorType],
    ['module', label('modules', d.module)],
    ['action', label('actions', d.action)],
    ['mesh', d.mesh],
    ['resourceKind', label('resourceKinds', d.resourceKind)],
    ['resourceName', d.resourceName],
    ['clientIP', d.clientIP || '—'],
    ['id', d.id],
    ['requestID', d.requestID || '—']
  ]
})
function retry() {
  // Keep keyboard events inside the drawer when the retry button disappears.
  title.value?.focus()
  load()
}
async function load() {
  loading.value = true
  errorKey.value = ''
  try {
    detail.value = (await getAuditLogAPI(props.record.id, props.record.mesh)).data
  } catch (error) {
    errorKey.value = auditError(error, true)
  } finally {
    loading.value = false
  }
}
onMounted(() => {
  load()
  window.addEventListener('resize', resize)
})
onBeforeUnmount(() => window.removeEventListener('resize', resize))
</script>
<style scoped lang="less">
.drawer-title,
.diff-labels {
  display: flex;
  gap: 12px;
  align-items: center;
  flex-wrap: wrap;
}
.detail-section {
  margin-bottom: 14px;
  overflow-wrap: anywhere;
}
.metadata-grid .da-kv-item {
  grid-template-columns: 120px minmax(0, 1fr);
}
.metadata-grid .da-kv-val {
  overflow-wrap: anywhere;
}
.diff-labels,
.hint {
  margin: 0;
  padding: 10px 14px;
  font-size: 13px;
  color: var(--da-text-secondary);
}
.diff-labels:not(.inline) span {
  flex: 1;
}
.snapshot-content {
  margin: 0;
  padding: 14px;
  overflow: auto;
  color: var(--da-text-default);
  font: 13px/1.5 var(--da-font-mono);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
@media (max-width: 540px) {
  .metadata-grid .da-kv-item {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
