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
  <section class="event-stream-panel">
    <header class="event-stream-toolbar">
      <div class="filter-group" role="group" aria-label="Event severity filter">
        <button
          v-for="option in filterOptions"
          :key="option.value"
          type="button"
          class="filter-pill"
          :class="{
            active: activeFilter === option.value,
            warning: option.value === 'warning' && warningCount > 0
          }"
          :aria-pressed="activeFilter === option.value"
          @click="activeFilter = option.value"
        >
          <span>{{ option.label }}</span>
          <span class="filter-count">{{ option.count }}{{ hasMore ? '+' : '' }}</span>
        </button>
      </div>

      <div class="retention-hint">
        <InfoCircleOutlined class="hint-icon" />
        <span>{{ $t('eventExpiryHint') }}</span>
      </div>
    </header>

    <div v-if="loading && events.length === 0" class="skeleton-list" aria-busy="true">
      <div v-for="n in 5" :key="n" class="skeleton-row">
        <span class="skeleton-block skeleton-time" />
        <span class="skeleton-dot" />
        <div class="skeleton-content">
          <span class="skeleton-block skeleton-msg" />
          <span class="skeleton-block skeleton-tag" />
        </div>
      </div>
    </div>

    <div v-else-if="filteredEvents.length === 0" class="event-empty">
      <a-empty
        :image="Empty.PRESENTED_IMAGE_SIMPLE"
        :description="
          events.length === 0
            ? $t('eventDomain.empty')
            : hasMore
              ? $t('eventDomain.emptyFilteredLoaded')
              : $t('eventDomain.emptyFiltered')
        "
      >
        <a-button v-if="hasMore" size="small" :loading="loadingMore" @click="tryLoadMore">
          {{ $t('eventDomain.loadMore') }}
        </a-button>
      </a-empty>
    </div>

    <ol v-else class="timeline-list">
      <li
        v-for="(item, index) in filteredEvents"
        :key="`${item.time}-${item.source}-${index}`"
        class="timeline-row"
        :class="{
          'is-warning': item.type === 'warning',
          'is-last': index === filteredEvents.length - 1
        }"
      >
        <time class="event-time">{{ item.time }}</time>

        <div class="timeline-rail" aria-hidden="true">
          <span class="status-dot" :class="item.type === 'warning' ? 'warning' : 'normal'" />
        </div>

        <div class="event-body">
          <div class="event-main">
            <span v-if="item.type === 'warning'" class="severity-badge">
              <WarningOutlined />
              {{ $t('eventDomain.warning') }}
            </span>
            <span class="event-message">{{ item.message }}</span>
          </div>

          <span v-if="item.source" class="source-badge">{{ item.source }}</span>
        </div>
      </li>
    </ol>

    <footer
      v-if="!loading && (filteredEvents.length > 0 || loadingMore)"
      class="event-stream-footer"
    >
      <template v-if="loadingMore">
        <a-spin size="small" />
        <span>{{ $t('eventDomain.loadingMore') }}</span>
      </template>
      <a-button v-else-if="hasMore" type="link" size="small" @click="tryLoadMore">
        {{ $t('eventDomain.loadMore') }}
      </a-button>
      <span v-else>{{ $t('eventDomain.noMore') }}</span>
    </footer>

    <div ref="loadMoreTriggerRef" class="load-more-trigger" />
  </section>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Empty } from 'ant-design-vue'
import { InfoCircleOutlined, WarningOutlined } from '@ant-design/icons-vue'
import type { EventItem } from '@/types/api'
import { PRIMARY_COLOR } from '@/base/constants'

type FilterType = 'all' | 'normal' | 'warning'

const props = defineProps<{
  events: EventItem[]
  loading: boolean
  loadingMore?: boolean
  hasMore?: boolean
}>()

const emit = defineEmits<{
  (e: 'loadMore'): void
}>()

const { t } = useI18n()
const primaryColor = PRIMARY_COLOR
const activeFilter = ref<FilterType>('all')
const loadMoreTriggerRef = ref<HTMLElement>()
let observer: IntersectionObserver | null = null

const warningCount = computed(() => props.events.filter((item) => item.type === 'warning').length)
const normalCount = computed(() => props.events.length - warningCount.value)

const filterOptions = computed(() => [
  { value: 'all' as const, label: t('eventDomain.all'), count: props.events.length },
  { value: 'normal' as const, label: t('eventDomain.normal'), count: normalCount.value },
  { value: 'warning' as const, label: t('eventDomain.warning'), count: warningCount.value }
])

const filteredEvents = computed(() => {
  if (activeFilter.value === 'all') {
    return props.events
  }
  if (activeFilter.value === 'warning') {
    return props.events.filter((item) => item.type === 'warning')
  }
  return props.events.filter((item) => item.type !== 'warning')
})

const tryLoadMore = () => {
  if (!props.loading && !props.loadingMore && props.hasMore) {
    emit('loadMore')
  }
}

onMounted(() => {
  if (!window.IntersectionObserver || !loadMoreTriggerRef.value) {
    return
  }
  observer = new IntersectionObserver((entries) => {
    if (entries.some((entry) => entry.isIntersecting)) {
      tryLoadMore()
    }
  })
  observer.observe(loadMoreTriggerRef.value)
})

onBeforeUnmount(() => {
  observer?.disconnect()
  observer = null
})
</script>

<style lang="less" scoped>
.event-stream-panel {
  background: #ffffff;
  border: 1px solid #eef0f4;
  border-radius: 10px;
  overflow: hidden;
}

.event-stream-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  padding: 12px 20px;
  background: #fafbfc;
  border-bottom: 1px solid #eef0f4;
  flex-wrap: wrap;
}

.filter-group {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.filter-pill {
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
  line-height: 20px;
  cursor: pointer;
  transition:
    background-color 0.15s ease,
    color 0.15s ease,
    border-color 0.15s ease;

  &:hover {
    background: #f1f5f9;
    color: #0f172a;
  }

  &:focus-visible {
    outline: 2px solid v-bind('primaryColor');
    outline-offset: 1px;
  }

  &.active {
    background: #ffffff;
    color: v-bind('primaryColor');
    border-color: #dbe3ea;
    box-shadow: 0 1px 2px rgba(15, 23, 42, 0.04);

    .filter-count {
      background: color-mix(in srgb, v-bind('primaryColor') 12%, #ffffff);
      color: v-bind('primaryColor');
    }
  }

  &.warning:not(.active) .filter-count {
    background: #fef3c7;
    color: #b45309;
  }

  &.warning.active {
    color: #b45309;
    border-color: #fde68a;

    .filter-count {
      background: #fef3c7;
      color: #b45309;
    }
  }
}

.filter-count {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 20px;
  height: 18px;
  padding: 0 6px;
  border-radius: 999px;
  background: #e2e8f0;
  color: #475569;
  font-size: 11.5px;
  font-variant-numeric: tabular-nums;
}

.retention-hint {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12.5px;
  color: #64748b;

  .hint-icon {
    font-size: 13px;
    color: #94a3b8;
  }
}

.timeline-list {
  list-style: none;
  margin: 0;
  padding: 6px 0;
}

.timeline-row {
  display: grid;
  grid-template-columns: 156px 28px minmax(0, 1fr);
  align-items: stretch;
  padding: 0 20px;
  transition: background-color 0.15s ease;

  &:hover {
    background: #f8fafc;
  }

  &.is-warning {
    background: #fffbeb;

    &:hover {
      background: #fef3c7;
    }
  }

  &.is-last {
    .timeline-rail::after {
      display: none;
    }

    .event-body {
      border-bottom: none;
    }
  }
}

.event-time {
  padding: 13px 12px 13px 0;
  font-size: 12.5px;
  line-height: 20px;
  color: #64748b;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
  text-align: right;
}

.timeline-rail {
  position: relative;
  display: flex;
  justify-content: center;
  padding-top: 19px;

  &::after {
    content: '';
    position: absolute;
    top: 27px;
    bottom: -19px;
    left: 50%;
    width: 1.5px;
    transform: translateX(-50%);
    background: #e5e7eb;
  }
}

.status-dot {
  position: relative;
  z-index: 1;
  width: 9px;
  height: 9px;
  border-radius: 50%;
  border: 2px solid #ffffff;
  flex-shrink: 0;

  &.normal {
    background: v-bind('primaryColor');
  }

  &.warning {
    background: #d97706;
  }
}

.event-body {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 16px;
  padding: 12px 0 12px 10px;
  border-bottom: 1px solid #f1f5f9;
  min-width: 0;
}

.event-main {
  display: flex;
  align-items: baseline;
  flex-wrap: wrap;
  gap: 8px;
  min-width: 0;
  flex: 1;
}

.severity-badge {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 1px 7px;
  border-radius: 4px;
  background: #fef3c7;
  border: 1px solid #fde68a;
  color: #b45309;
  font-size: 11.5px;
  font-weight: 500;
  line-height: 18px;
  flex-shrink: 0;
}

.event-message {
  font-size: 13.5px;
  line-height: 21px;
  color: #1f2937;
  word-break: break-word;
}

.source-badge {
  flex-shrink: 0;
  padding: 1px 8px;
  border-radius: 4px;
  background: #f1f5f9;
  border: 1px solid #e2e8f0;
  color: #475569;
  font-size: 12px;
  line-height: 20px;
  font-weight: 500;
}

.event-empty {
  padding: 48px 20px;
}

.event-stream-footer {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  padding: 12px 20px;
  border-top: 1px solid #f1f5f9;
  font-size: 12.5px;
  color: #94a3b8;
}

.skeleton-list {
  padding: 8px 20px;
}

.skeleton-row {
  display: grid;
  grid-template-columns: 156px 28px minmax(0, 1fr);
  align-items: center;
  padding: 14px 0;
  border-bottom: 1px solid #f1f5f9;

  &:last-child {
    border-bottom: none;
  }
}

.skeleton-block {
  display: inline-block;
  height: 14px;
  border-radius: 4px;
  background: #eef2f6;
  animation: skeleton-pulse 1.4s ease-in-out infinite;
}

.skeleton-time {
  width: 118px;
  justify-self: end;
  margin-right: 12px;
}

.skeleton-dot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: #e2e8f0;
  justify-self: center;
}

.skeleton-content {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  padding-left: 10px;
}

.skeleton-msg {
  width: 62%;
}

.skeleton-tag {
  width: 56px;
}

.load-more-trigger {
  width: 100%;
  height: 1px;
}

@keyframes skeleton-pulse {
  0%,
  100% {
    opacity: 1;
  }
  50% {
    opacity: 0.45;
  }
}

@media (prefers-reduced-motion: reduce) {
  .skeleton-block,
  .filter-pill,
  .timeline-row {
    animation: none;
    transition: none;
  }
}

@media (max-width: 768px) {
  .event-stream-toolbar {
    padding: 10px 14px;
  }

  .timeline-row {
    grid-template-columns: 20px minmax(0, 1fr);
    padding: 0 14px;
  }

  .event-time {
    grid-column: 2;
    padding: 10px 0 0 8px;
    text-align: left;
    font-size: 12px;
  }

  .timeline-rail {
    grid-row: 1 / span 2;
    padding-top: 16px;
  }

  .event-body {
    grid-column: 2;
    padding: 4px 0 12px 8px;
  }
}
</style>
