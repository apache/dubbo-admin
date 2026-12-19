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
  <div class="__container_search_table da-panel">
    <div class="search-query-container">
      <div class="search-toolbar">
        <a-form class="search-form" layout="inline" @submit.prevent="searchDomain.onSearch()">
          <template v-for="q in searchDomain.params" :key="q.param">
            <a-form-item class="search-field" :label="$t(q.label)">
              <template v-if="q.dict && q.dict.length > 0">
                <a-radio-group
                  v-if="q.dictType === 'BUTTON'"
                  button-style="solid"
                  v-model:value="searchDomain.queryForm[q.param]"
                >
                  <a-radio-button
                    v-for="item in q.dict"
                    :key="String(item.value)"
                    :value="item.value"
                  >
                    {{ $t(item.label) }}
                  </a-radio-button>
                </a-radio-group>
                <a-select
                  v-else
                  class="select-type"
                  allow-clear
                  :style="q.style"
                  v-model:value="searchDomain.queryForm[q.param]"
                >
                  <a-select-option
                    v-for="item in [...q.dict, { label: 'none', value: '' }]"
                    :key="String(item.value)"
                    :value="item.value"
                  >
                    {{ $t(item.label) }}
                  </a-select-option>
                </a-select>
              </template>

              <a-input
                v-else
                allow-clear
                :style="q.style"
                :placeholder="$t('placeholder.' + (q.placeholder || 'typeDefault'))"
                v-model:value="searchDomain.queryForm[q.param]"
                @pressEnter="searchDomain.onSearch()"
              />
            </a-form-item>
          </template>
          <a-form-item class="search-submit">
            <a-button type="primary" @click="searchDomain.onSearch()">
              <template #icon>
                <SearchOutlined />
              </template>
              {{ $t('searchDomain.search') }}
            </a-button>
          </a-form-item>
        </a-form>

        <div class="toolbar-actions">
          <slot name="customOperation"></slot>
          <a-popover
            v-model:open="commonTool.customColumns"
            trigger="click"
            placement="bottomRight"
            overlayClassName="da-column-popover"
          >
            <template #title>
              <span class="column-popover-title">{{ $t('searchDomain.customColumns') }}</span>
            </template>
            <template #content>
              <div class="column-list">
                <button
                  v-for="(item, idx) in searchDomain?.table.columns"
                  :key="item.key || item.dataIndex || idx"
                  type="button"
                  class="column-item"
                  :class="{ hidden: item.__hide }"
                  @click="hideColumn(item)"
                >
                  <EyeInvisibleOutlined v-if="item.__hide" class="column-item-icon" />
                  <EyeOutlined v-else class="column-item-icon" />
                  <span class="column-item-label">{{ item.title }}</span>
                </button>
              </div>
            </template>
            <a-tooltip :title="$t('searchDomain.customColumns')">
              <button
                type="button"
                class="column-trigger-btn"
                :class="{ active: commonTool.customColumns }"
                :aria-label="$t('searchDomain.customColumns')"
              >
                <SettingOutlined />
              </button>
            </a-tooltip>
          </a-popover>
        </div>
      </div>
    </div>

    <div class="search-table-container">
      <a-table
        class="da-table"
        :loading="searchDomain.table.loading"
        :pagination="pagination"
        :scroll="{
          scrollToFirstRowOnChange: true,
          y: searchDomain.tableStyle?.scrollY || undefined,
          x: resolvedScrollX
        }"
        :columns="searchDomain?.table.columns.filter((x: any) => !x.__hide)"
        :data-source="searchDomain?.result"
        @change="handleTableChange"
      >
        <template #emptyText>
          <a-empty :image="Empty.PRESENTED_IMAGE_SIMPLE" :description="$t('noData')" />
        </template>
        <template #bodyCell="{ text, record, index, column }">
          <span v-if="column.key === 'idx'" class="da-tabular">{{ index + 1 }}</span>
          <span v-else-if="text === 'skeleton-loading'">
            <a-skeleton-button active size="small" />
          </span>
          <slot
            v-else
            name="bodyCell"
            :text="text"
            :record="record"
            :index="index"
            :column="column"
          />
        </template>
      </a-table>
    </div>
  </div>
</template>

<script setup lang="ts">
import type { ComponentInternalInstance } from 'vue'
import { computed, getCurrentInstance, inject, reactive } from 'vue'
import {
  EyeInvisibleOutlined,
  EyeOutlined,
  SearchOutlined,
  SettingOutlined
} from '@ant-design/icons-vue'
import { Empty, message } from 'ant-design-vue'
import { PROVIDE_INJECT_KEY } from '@/base/enums/ProvideInject'
import type { SearchDomain } from '@/utils/SearchUtil'

const commonTool = reactive({
  customColumns: false
})

const {
  appContext: {
    config: { globalProperties }
  }
} = getCurrentInstance() as ComponentInternalInstance

const searchDomain: SearchDomain | any = inject(PROVIDE_INJECT_KEY.SEARCH_DOMAIN)

searchDomain.table.columns.forEach((column: any) => {
  if (column.title && typeof column.title === 'string') {
    const tmp = column.title
    column.title = computed(() => globalProperties.$t(tmp))
  }
})

const resolvedScrollX = computed(() => {
  const x = searchDomain.tableStyle?.scrollX
  if (!x) return 'max-content'
  if (x === '100' || x === 100) return 'max-content'
  return x
})

const pagination: any = computed(() => {
  if (searchDomain.noPaged) {
    return false
  }
  return {
    pageSize: searchDomain.paged.pageSize,
    current: searchDomain.paged.curPage,
    total: searchDomain.paged.total,
    showSizeChanger: true,
    showTotal: (v: any) =>
      `${globalProperties.$t('searchDomain.total')}: ${v} ${globalProperties.$t('searchDomain.unit')}`
  }
})

const handleTableChange = (pag: { pageSize: number; current: number }) => {
  searchDomain.paged.pageSize = pag.pageSize
  searchDomain.paged.curPage = pag.current
  searchDomain.onSearch()
}

function hideColumn(item: any) {
  const visible = searchDomain?.table.columns.filter((x: any) => !x.__hide)
  if (!item.__hide && visible.length <= 1) {
    message.warn(globalProperties.$t('searchDomain.minOneColumn'))
    return
  }
  item.__hide = !item.__hide
}
</script>
<style lang="less" scoped>
.__container_search_table {
  .search-query-container {
    background: var(--da-bg-subtle);
    border-bottom: 1px solid var(--da-border-subtle);
    padding: 14px 18px;
  }

  .search-toolbar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 12px 16px;
  }

  .search-form {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 10px 16px;
    flex: 1;
    min-width: 0;

    :deep(.ant-form-item) {
      margin-inline-end: 0;
      margin-bottom: 0;
    }

    :deep(.ant-form-item-label > label) {
      font-size: 13px;
      font-weight: 500;
      color: var(--da-text-secondary);
    }
  }

  .select-type {
    min-width: 168px;
  }

  .toolbar-actions {
    display: inline-flex;
    align-items: center;
    gap: 10px;
    flex-shrink: 0;
  }

  .column-trigger-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 32px;
    height: 32px;
    border: 1px solid var(--da-border-default);
    border-radius: var(--da-radius-sm);
    background: var(--da-bg-surface);
    color: var(--da-text-secondary);
    font-size: 15px;
    cursor: pointer;
    transition:
      background-color var(--da-duration-fast) ease,
      border-color var(--da-duration-fast) ease,
      color var(--da-duration-fast) ease;

    &:hover,
    &.active {
      border-color: var(--da-primary-border);
      background: var(--da-primary-soft);
      color: var(--da-primary);
    }
  }

  .search-table-container {
    background: var(--da-bg-surface);
  }

  .da-table {
    :deep(.ant-table) {
      background: var(--da-bg-surface);
      font-size: 13.5px;
    }

    :deep(.ant-table-thead > tr > th) {
      background: var(--da-bg-subtle);
      color: var(--da-text-secondary);
      font-size: 12.5px;
      font-weight: 600;
      border-bottom: 1px solid var(--da-border-subtle);
      padding: 11px 16px;

      &::before {
        display: none;
      }
    }

    :deep(.ant-table-tbody > tr > td) {
      padding: 12px 16px;
      border-bottom: 1px solid var(--da-border-subtle);
      color: var(--da-text-default);
    }

    :deep(.ant-table-tbody > tr:hover > td) {
      background: var(--da-bg-subtle);
    }

    :deep(.ant-pagination) {
      margin: 0 !important;
      padding: 12px 18px;
      border-top: 1px solid var(--da-border-subtle);
      background: var(--da-bg-surface);
      font-variant-numeric: tabular-nums;
    }
  }
}
</style>
<style lang="less">
.da-column-popover {
  .column-popover-title {
    font-size: 13px;
    font-weight: 600;
    color: var(--da-text-primary);
  }

  .column-list {
    display: flex;
    flex-direction: column;
    gap: 2px;
    max-height: 240px;
    overflow-y: auto;
    min-width: 176px;
  }

  .column-item {
    display: flex;
    align-items: center;
    gap: 8px;
    width: 100%;
    padding: 6px 8px;
    border: none;
    border-radius: var(--da-radius-sm);
    background: transparent;
    color: var(--da-text-default);
    font-size: 13px;
    text-align: left;
    cursor: pointer;
    transition:
      background-color var(--da-duration-fast) ease,
      color var(--da-duration-fast) ease;

    &:hover {
      background: var(--da-bg-hover);
      color: var(--da-primary);
    }

    &.hidden {
      color: var(--da-text-faint);
    }
  }

  .column-item-icon {
    font-size: 15px;
    flex-shrink: 0;
  }

  .column-item-label {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
}
</style>
