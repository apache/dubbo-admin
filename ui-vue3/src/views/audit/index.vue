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
  <main class="audit-page">
    <div class="page-heading">
      <div>
        <h1 class="page-title">{{ t('operationAuditDomain.title') }}</h1>
        <span class="page-subtitle da-tabular" v-if="lastUpdated">{{
          t('operationAuditDomain.updated', { time: lastUpdated })
        }}</span>
      </div>
      <a-button class="refresh-button" :loading="loading" @click="loadLogs">
        <template #icon><ReloadOutlined /></template>
        {{ t('refresh') }}
      </a-button>
    </div>

    <section class="da-panel filter-panel" aria-labelledby="audit-filters-title">
      <div class="da-panel-header">
        <h2 id="audit-filters-title" class="da-panel-title">
          {{ t('operationAuditDomain.filters') }}
        </h2>
        <span class="filter-context">{{ meshContextLabel }}</span>
      </div>
      <a-form class="filter-form" layout="vertical" :model="filters" @finish="search">
        <a-form-item :label="t('operationAuditDomain.actor')" name="actor">
          <a-input
            v-model:value="filters.actor"
            allow-clear
            :placeholder="t('operationAuditDomain.actorPlaceholder')"
          />
        </a-form-item>
        <a-form-item :label="t('operationAuditDomain.module')" name="module">
          <a-select
            v-model:value="filters.module"
            allow-clear
            :placeholder="t('operationAuditDomain.allModules')"
          >
            <a-select-option
              v-for="option in moduleOptions"
              :key="option.value"
              :value="option.value"
              >{{ t(option.label) }}</a-select-option
            >
          </a-select>
        </a-form-item>
        <a-form-item :label="t('operationAuditDomain.action')" name="action">
          <a-select
            v-model:value="filters.action"
            allow-clear
            :placeholder="t('operationAuditDomain.allActions')"
          >
            <a-select-option
              v-for="option in actionOptions"
              :key="option.value"
              :value="option.value"
              >{{ t(option.label) }}</a-select-option
            >
          </a-select>
        </a-form-item>
        <a-form-item :label="t('operationAuditDomain.mesh')" name="mesh">
          <a-select
            v-model:value="filters.mesh"
            :placeholder="t('operationAuditDomain.currentMesh')"
          >
            <a-select-option value="">{{ t('operationAuditDomain.currentMesh') }}</a-select-option>
            <a-select-option :value="ALL_MESHES">{{
              t('operationAuditDomain.allMeshes')
            }}</a-select-option>
            <a-select-option v-for="option in meshes" :key="option.id" :value="option.id">{{
              option.name || option.id
            }}</a-select-option>
          </a-select>
        </a-form-item>
        <a-form-item :label="t('operationAuditDomain.resourceKind')" name="resourceKind">
          <a-select
            v-model:value="filters.resourceKind"
            allow-clear
            :placeholder="t('operationAuditDomain.allResources')"
          >
            <a-select-option
              v-for="option in resourceOptions"
              :key="option.value"
              :value="option.value"
              >{{ t(option.label) }}</a-select-option
            >
          </a-select>
        </a-form-item>
        <a-form-item :label="t('operationAuditDomain.resourceName')" name="resourceName">
          <a-input
            v-model:value="filters.resourceName"
            allow-clear
            :placeholder="t('operationAuditDomain.resourceNamePlaceholder')"
          />
        </a-form-item>
        <a-form-item :label="t('operationAuditDomain.status')" name="status">
          <a-select
            v-model:value="filters.status"
            allow-clear
            :placeholder="t('operationAuditDomain.allStatuses')"
          >
            <a-select-option value="success">{{
              t('operationAuditDomain.success')
            }}</a-select-option>
            <a-select-option value="failure">{{
              t('operationAuditDomain.failure')
            }}</a-select-option>
          </a-select>
        </a-form-item>
        <a-form-item
          name="timeRange"
          class="time-field"
          :help="invalidRange ? t('operationAuditDomain.invalidRange') : undefined"
          :validate-status="invalidRange ? 'error' : undefined"
          :label="t('operationAuditDomain.timeRange')"
        >
          <a-range-picker
            v-model:value="filters.timeRange"
            show-time
            :allow-clear="true"
            :placeholder="[t('operationAuditDomain.startTime'), t('operationAuditDomain.endTime')]"
          />
        </a-form-item>
        <div class="filter-actions">
          <a-button @click="resetFilters">{{ t('reset') }}</a-button>
          <a-button type="primary" html-type="submit"
            ><SearchOutlined />{{ t('searchDomain.search') }}</a-button
          >
        </div>
      </a-form>
    </section>

    <a-alert
      v-if="errorMessage"
      class="audit-alert"
      type="error"
      show-icon
      :message="t(`operationAuditDomain.${errorMessage}`)"
    >
      <template #action
        ><a-button type="link" size="small" @click="loadLogs">{{
          t('operationAuditDomain.retry')
        }}</a-button></template
      >
    </a-alert>

    <section v-else class="da-panel result-panel" aria-labelledby="audit-results-title">
      <div class="da-panel-header result-heading">
        <h2 id="audit-results-title" class="da-panel-title">
          {{ t('operationAuditDomain.results') }}
        </h2>
        <span aria-live="polite" class="result-total da-tabular">{{
          t('operationAuditDomain.total', { total })
        }}</span>
      </div>
      <a-table
        class="audit-table"
        :loading="loading"
        :columns="columns"
        :data-source="items"
        :pagination="pagination"
        :scroll="{ x: 1040 }"
        table-layout="fixed"
        :custom-row="rowProps"
        row-key="id"
        @change="onTableChange"
      >
        <template #emptyText
          ><a-empty
            :description="loading ? t('operationAuditDomain.loading') : t(emptyDescription)"
        /></template>
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'timestamp'"
            ><span class="da-tabular time-value">{{ formatTime(record.timestamp) }}</span></template
          >
          <template v-else-if="column.key === 'actor'"
            ><span class="da-mono actor-value" :title="record.actor">{{
              displayActor(record)
            }}</span></template
          >
          <template v-else-if="column.key === 'module'">{{
            label('modules', record.module)
          }}</template>
          <template v-else-if="column.key === 'action'"
            ><span class="da-meta-tag">{{ label('actions', record.action) }}</span></template
          >
          <template v-else-if="column.key === 'mesh'"
            ><span class="da-mono actor-value" :title="record.mesh">{{
              record.mesh || '—'
            }}</span></template
          >
          <template v-else-if="column.key === 'resource'"
            ><div class="resource-cell">
              <span class="resource-kind">{{ label('resourceKinds', record.resourceKind) }}</span
              ><span class="da-mono resource-name" :title="record.resourceName">{{
                record.resourceName || '—'
              }}</span>
            </div></template
          >
          <template v-else-if="column.key === 'status'"
            ><span class="da-status-badge" :class="statusClass(record.status)">{{
              statusLabel(record.status)
            }}</span></template
          >
          <template v-else-if="column.key === 'durationMs'"
            ><span class="da-tabular">{{ record.durationMs }} ms</span></template
          >
          <template v-else-if="column.key === 'operation'"
            ><a-button type="link" size="small" @click.stop="selected = record">{{
              t('operationAuditDomain.viewDetail')
            }}</a-button></template
          >
        </template>
      </a-table>
    </section>

    <AuditDetailDrawer
      v-if="selected"
      :key="selected.id"
      :record="selected"
      @close="selected = undefined"
    />
  </main>
</template>
<script setup lang="ts">
import { computed, ref, shallowRef, onMounted, onBeforeUnmount } from 'vue'
import { useI18n } from 'vue-i18n'
import dayjs from 'dayjs'
import { ReloadOutlined, SearchOutlined } from '@ant-design/icons-vue'
import { listAuditLogsAPI, type AuditSummary } from '@/api/service/audit'
import { meshesSearch } from '@/api/service/globalSearch'
import { useMeshStore, type MeshOption } from '@/stores/mesh'
import {
  ALL_MESHES,
  auditTimeRange,
  buildAuditQuery,
  displayActor,
  auditError,
  type AuditFilters
} from './auditQuery'
import { useAuditLabels, statusClass } from './labels'
import AuditDetailDrawer from './AuditDetailDrawer.vue'
defineOptions({ name: 'OperationAudit' })
const { t } = useI18n()
const { label, statusLabel } = useAuditLabels()
const meshStore = useMeshStore()
const filters = ref<AuditFilters>({ mesh: '' })
const applied = shallowRef<AuditFilters>({})
const meshes = ref<MeshOption[]>([])
const items = ref<AuditSummary[]>([])
const selected = ref<AuditSummary>()
const total = ref(0)
const page = ref(1)
const pageSize = ref(15)
const loading = ref(false)
const errorMessage = ref('')
const lastUpdated = ref('')
const invalidRange = computed(() => {
  const range = auditTimeRange(filters.value.timeRange)
  return range && !range[0].isBefore(range[1])
})
const moduleOptions = [
  { value: 'traffic', label: 'operationAuditDomain.modules.traffic' },
  { value: 'testing', label: 'operationAuditDomain.modules.testing' }
]
const actionOptions = [
  'create',
  'update',
  'delete',
  'rollback',
  'enable',
  'disable',
  'toggle',
  'invoke'
].map((value) => ({ value, label: `operationAuditDomain.actions.${value}` }))
const resourceOptions = [
  'DynamicConfig',
  'ConditionRoute',
  'TagRoute',
  'AffinityRoute',
  'ScriptRoute',
  'Instance',
  'Service'
].map((value) => ({ value, label: `operationAuditDomain.resourceKinds.${value}` }))

const columns = computed(() => [
  { title: t('operationAuditDomain.time'), key: 'timestamp', width: 165 },
  { title: t('operationAuditDomain.actor'), key: 'actor', width: 110 },
  { title: t('operationAuditDomain.module'), key: 'module', width: 116 },
  { title: t('operationAuditDomain.action'), key: 'action', width: 96 },
  { title: t('operationAuditDomain.mesh'), key: 'mesh', width: 94 },
  { title: t('operationAuditDomain.resource'), key: 'resource' },
  { title: t('operationAuditDomain.status'), key: 'status', width: 96 },
  { title: t('operationAuditDomain.duration'), key: 'durationMs', width: 86 },
  {
    title: t('operationAuditDomain.operation'),
    key: 'operation',
    width: 100,
    fixed: 'right' as const
  }
])
const pagination = computed(() => ({
  current: page.value,
  pageSize: pageSize.value,
  total: total.value,
  showSizeChanger: true,
  pageSizeOptions: ['10', '15', '30', '50', '100'],
  responsive: true,
  showLessItems: true
}))
const meshContextLabel = computed(() =>
  applied.value.mesh === ALL_MESHES
    ? t('operationAuditDomain.allMeshes')
    : applied.value.mesh || meshStore.mesh || t('operationAuditDomain.noMesh')
)
const emptyDescription = computed(() =>
  Object.values(applied.value).some((value) => value || value === ALL_MESHES)
    ? 'operationAuditDomain.noFilteredResults'
    : 'operationAuditDomain.empty'
)
const formatTime = (value: string) => dayjs(value).format('YYYY-MM-DD HH:mm:ss')
const rowProps = (record: AuditSummary) => ({
  onClick: () => {
    selected.value = record
  }
})
let sequence = 0
async function loadLogs(): Promise<void> {
  const current = ++sequence
  loading.value = true
  errorMessage.value = ''
  try {
    const { params, allMeshes } = buildAuditQuery(applied.value, page.value, pageSize.value)
    const { data } = await listAuditLogsAPI(params, allMeshes)
    if (current !== sequence) return
    total.value = data.pageInfo.total
    const lastPage = Math.max(1, Math.ceil(total.value / pageSize.value))
    if (page.value > lastPage) {
      page.value = lastPage
      if (total.value > 0) return loadLogs()
    }
    items.value = data.list
    lastUpdated.value = dayjs().format('HH:mm:ss')
  } catch (error) {
    if (current !== sequence) return
    items.value = []
    total.value = 0
    errorMessage.value = auditError(error)
  } finally {
    if (current === sequence) loading.value = false
  }
}
function search() {
  if (invalidRange.value) return
  applied.value = { ...filters.value }
  page.value = 1
  loadLogs()
}
function resetFilters() {
  filters.value = { mesh: '' }
  search()
}
function onTableChange(next: { pageSize: number; current: number }) {
  page.value = next.pageSize === pageSize.value ? next.current : 1
  pageSize.value = next.pageSize
  loadLogs()
}
onMounted(() => {
  meshesSearch()
    .then(({ data }) => {
      if (Array.isArray(data)) meshes.value = data
    })
    .catch(() => {
      meshes.value = []
    })
  loadLogs()
})
onBeforeUnmount(() => {
  sequence++
})
</script>
<style scoped lang="less">
.audit-page {
  display: flex;
  flex-direction: column;
  gap: 14px;
  min-width: 0;
}
.page-heading {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 18px;
}
.page-title {
  margin: 0;
  color: var(--da-text-primary);
  font-size: 20px;
  font-weight: 600;
  line-height: 1.3;
}
.page-subtitle {
  margin: 5px 0 0;
  color: var(--da-text-muted);
  font-size: 13px;
}
.refresh-button {
  flex-shrink: 0;
}
.filter-context {
  color: var(--da-text-muted);
  font-size: 12px;
  font-family: var(--da-font-mono);
}
.filter-form {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  gap: 10px 14px;
  padding: 14px 18px 16px;
}
.filter-form :deep(.ant-form-item) {
  margin: 0;
  min-width: 0;
}
.filter-form :deep(input::placeholder),
.filter-form :deep(.ant-select-selection-placeholder) {
  color: var(--da-text-muted);
}
.filter-form :deep(.ant-btn-primary) {
  color: var(--da-primary-contrast);
}
.audit-table :deep(.ant-btn-link) {
  color: var(--da-text-secondary);
  text-decoration: underline;
  text-decoration-color: var(--da-primary);
  text-underline-offset: 4px;
}
.filter-form :deep(.ant-form-item-label) {
  padding: 0 0 4px;
}
.filter-form :deep(.ant-form-item-label > label) {
  color: var(--da-text-secondary);
  font-size: 12px;
}
.filter-actions {
  display: flex;
  align-items: end;
  justify-content: flex-end;
  gap: 8px;
  padding-bottom: 1px;
}
.time-field {
  grid-column: span 2;
}
.audit-alert {
  margin: 0;
}
.result-heading {
  min-height: 48px;
}
.result-total {
  color: var(--da-text-muted);
  font-size: 12px;
}
.audit-table :deep(.ant-table-thead > tr > th) {
  background: var(--da-bg-subtle);
  color: var(--da-text-secondary);
  font-size: 12px;
}
.audit-table :deep(.ant-table-tbody > tr > td) {
  padding: 11px 14px;
  vertical-align: middle;
}
.time-value {
  color: var(--da-text-muted);
  white-space: nowrap;
}
.actor-value,
.resource-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.resource-cell {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.resource-kind {
  color: var(--da-text-muted);
  font-size: 12px;
}
.resource-name {
  color: var(--da-text-default);
}

.page-heading > div {
  display: flex;
  align-items: baseline;
  flex-wrap: wrap;
  gap: 6px 14px;
}
.filter-context {
  overflow-wrap: anywhere;
}
.filter-form :deep(.ant-picker) {
  width: 100%;
}
.filter-form :deep(.ant-form-item-control-input-content) {
  min-width: 0;
}
.actor-value {
  display: block;
}
.audit-table :deep(.ant-table-row) {
  cursor: pointer;
}
.audit-table :deep(.ant-table-cell) {
  padding: 10px 12px;
  font-size: 13px;
}
.audit-table :deep(.ant-pagination) {
  margin: 12px 16px;
  font-variant-numeric: tabular-nums;
}
@media (max-width: 1260px) {
  .filter-form {
    grid-template-columns: repeat(4, minmax(0, 1fr));
  }
  .filter-actions {
    grid-column: span 2;
  }
}
@media (max-width: 1100px) {
  .filter-form {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
  .filter-actions {
    grid-column: 1/-1;
  }
}
@media (max-width: 900px) {
  .filter-form {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .time-field {
    grid-column: 1/-1;
  }
}
@media (max-width: 600px) {
  .filter-form {
    grid-template-columns: minmax(0, 1fr);
    padding: 12px;
  }
  .filter-actions {
    flex-wrap: wrap;
  }
  .page-heading {
    gap: 6px;
  }
  .page-subtitle {
    display: none;
  }
  .time-field :deep(.ant-picker-input input) {
    font-size: 12px;
  }
  .audit-table :deep(.ant-table-cell-fix-right) {
    position: static !important;
  }
}
</style>
