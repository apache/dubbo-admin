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
  <a-drawer
    :open="open"
    placement="right"
    width="min(92vw, 480px)"
    :destroyOnClose="false"
    @close="$emit('update:open', false)"
  >
    <template #title>
      <div class="drawer-title">
        <a-typography-text strong class="drawer-title-text da-mono">{{ title }}</a-typography-text>
        <a-tag v-if="latestRecordedVersionNo !== undefined" color="blue" class="drawer-badge">{{
          t('ruleVersionDomain.latestRecordedVersionBadge', {
            versionNo: latestRecordedVersionNo
          })
        }}</a-tag>
      </div>
    </template>

    <a-alert v-if="error" type="warning" show-icon :message="error" class="history-alert">
      <template #action>
        <a-button size="small" type="link" @click="$emit('reload')">{{
          t('ruleVersionDomain.reload')
        }}</a-button>
      </template>
    </a-alert>

    <a-spin :spinning="loading">
      <a-empty v-if="!items.length" :description="t('ruleVersionDomain.empty')" />
      <div v-else class="history-list">
        <div
          v-for="item in items"
          :key="item.versionNo"
          class="history-item"
          :class="{ current: isLatestItem(item) }"
        >
          <div class="history-head">
            <a-space :size="6" wrap>
              <span class="version-pill da-mono">v{{ item.versionNo }}</span>
              <span class="da-meta-tag">{{ sourceLabel(item.source) }}</span>
              <span v-if="isLatestItem(item)" class="da-status-badge is-active">{{
                t('ruleVersionDomain.latestRecorded')
              }}</span>
            </a-space>
          </div>
          <div class="history-body">
            <div class="history-meta-row">
              <span class="meta-author">{{ authorLabel(item.author) }}</span>
              <span class="meta-dot">·</span>
              <span class="meta-time da-tabular"
                >{{ t('ruleVersionDomain.modifiedAt') }}: {{ createdAtLabel(item.createdAt) }}</span
              >
            </div>
            <div v-if="item.reason" class="history-reason">
              <span class="reason-label">{{ reasonLabel(item) }}:</span>
              <span>{{ item.reason }}</span>
            </div>
          </div>
          <div class="history-actions">
            <a-space :size="4">
              <a-button type="link" size="small" @click="$emit('view-json', item)">{{
                t('ruleVersionDomain.view')
              }}</a-button>
              <a-button type="link" size="small" @click="$emit('diff-current', item)">{{
                t('ruleVersionDomain.diffCurrent')
              }}</a-button>
              <a-tooltip v-if="isRollbackDisabled(item)" :title="rollbackDisabledReason(item)">
                <span>
                  <a-button type="link" size="small" disabled>{{
                    t('ruleVersionDomain.rollback')
                  }}</a-button>
                </span>
              </a-tooltip>
              <a-button v-else type="link" size="small" @click="$emit('rollback', item)">{{
                t('ruleVersionDomain.rollback')
              }}</a-button>
            </a-space>
          </div>
        </div>
      </div>
    </a-spin>
  </a-drawer>
</template>

<script setup lang="ts">
import type { RuleVersion } from '@/api/service/traffic'
import dayjs from 'dayjs'
import { useI18n } from 'vue-i18n'

const props = defineProps<{
  open: boolean
  title: string
  items: RuleVersion[]
  latestRecordedVersionNo?: number
  loading?: boolean
  error?: string
}>()

defineEmits(['update:open', 'view-json', 'diff-current', 'rollback', 'reload'])

const { t } = useI18n()

const isLatestItem = (item: RuleVersion) =>
  props.latestRecordedVersionNo !== undefined
    ? item.versionNo === props.latestRecordedVersionNo
    : item.isLatestRecorded

const sourceLabels: Record<string, string> = {
  ADMIN: 'ruleVersionDomain.sourceAdmin',
  UPSTREAM: 'ruleVersionDomain.sourceUpstream',
  BOOTSTRAP: 'ruleVersionDomain.sourceBootstrap',
  ROLLBACK: 'ruleVersionDomain.sourceRollback'
}

const sourceLabel = (source: string) => (sourceLabels[source] ? t(sourceLabels[source]) : source)

const authorLabel = (author: string) => author.replace(/^system:/, '')

const createdAtLabel = (createdAt: string) => dayjs(createdAt).format('YYYY/M/D HH:mm:ss')

const isRollbackDisabled = (item: RuleVersion) => item.operation === 'DELETE'

const rollbackDisabledReason = (item: RuleVersion) => {
  if (item.operation === 'DELETE') return t('ruleVersionDomain.rollbackDeleteDisabled')
  return ''
}

const reasonLabel = (item: RuleVersion) => {
  if (item.source === 'ROLLBACK') return t('ruleVersionDomain.rollbackReason')
  if (item.operation === 'CREATE' || item.operation === 'UPDATE') {
    return t('ruleVersionDomain.changeReason')
  }
  return t('ruleVersionDomain.reason')
}
</script>

<style scoped lang="less">
.drawer-title {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.drawer-title-text {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.drawer-badge {
  margin-inline-end: 0;
  flex-shrink: 0;
}

.history-alert {
  margin-bottom: 12px;
}

.history-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.history-item {
  padding: 13px 14px 10px;
  background: var(--da-bg-surface);
  border: 1px solid var(--da-border-subtle);
  border-radius: var(--da-radius-md);
  transition: border-color var(--da-duration-fast) ease;

  &:hover {
    border-color: var(--da-border-strong);
  }

  &.current {
    border-color: var(--da-success-border);
    background: color-mix(in srgb, var(--da-success-bg) 55%, var(--da-bg-surface));
  }
}

.version-pill {
  display: inline-flex;
  align-items: center;
  padding: 1px 8px;
  border-radius: 5px;
  background: var(--da-primary-soft);
  border: 1px solid var(--da-primary-border);
  color: var(--da-primary);
  font-size: 12px;
  font-weight: 600;
  line-height: 20px;
}

.history-head {
  margin-bottom: 8px;
}

.history-body {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin-bottom: 8px;
  font-size: 12.5px;
  color: var(--da-text-secondary);
}

.history-meta-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}

.meta-author {
  font-weight: 500;
  color: var(--da-text-default);
}

.meta-dot {
  color: var(--da-text-faint);
}

.meta-time {
  color: var(--da-text-muted);
}

.history-reason {
  padding: 6px 8px;
  border-radius: var(--da-radius-sm);
  background: var(--da-bg-subtle);
  border: 1px solid var(--da-border-subtle);
  color: var(--da-text-default);
  line-height: 1.5;
  word-break: break-word;
}

.reason-label {
  font-weight: 500;
  color: var(--da-text-muted);
  margin-right: 4px;
}

.history-actions {
  border-top: 1px solid var(--da-border-subtle);
  padding-top: 6px;
  margin-inline: -6px;
}
</style>
