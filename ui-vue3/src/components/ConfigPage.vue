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
  <section class="config-workbench">
    <aside class="config-sidebar">
      <div class="sidebar-header">
        <span class="sidebar-title">{{ $t('sceneConfig') }}</span>
        <span class="item-count">{{ options.list.length }}</span>
      </div>

      <ul class="config-nav-list" :aria-label="$t('sceneConfig')">
        <li v-for="(item, i) in options.list" :key="String(item.key)">
          <button
            type="button"
            class="config-nav-item"
            :class="{ active: i === activeIndex }"
            :aria-pressed="i === activeIndex"
            @click="selectOption(i)"
          >
            <span class="nav-indicator" aria-hidden="true" />
            <span class="nav-label">{{ $t(String(item.title)) }}</span>
          </button>
        </li>
      </ul>
    </aside>

    <div class="config-main">
      <header class="config-header">
        <h3 class="config-title">{{ $t(String(currentOption.title)) }}</h3>
        <a-button
          v-if="currentOption?.ext"
          type="primary"
          size="small"
          :disabled="waitResponse || Boolean(loading) || Boolean(loadError)"
          @click="currentOption?.ext?.fun(currentOption?.form?.rules)"
        >
          {{ currentOption?.ext?.title }}
        </a-button>
      </header>

      <a-spin wrapper-class-name="config-spin" :spinning="waitResponse || Boolean(loading)">
        <div class="config-body">
          <a-alert
            v-if="loadError"
            type="error"
            show-icon
            :message="loadError"
            class="config-load-error"
          >
            <template #action>
              <a-button size="small" type="primary" ghost @click="emit('retry')">
                {{ $t('configPage.retry') }}
              </a-button>
            </template>
          </a-alert>
          <a-form
            ref="__config_form"
            :key="activeIndex"
            :model="currentOption.form"
            :label-col="{ style: { width: '112px' } }"
            layout="horizontal"
            class="config-form"
          >
            <slot :name="'form_' + currentOption.key" :current="currentOption"></slot>
          </a-form>
        </div>

        <footer v-if="currentOption?.submit || currentOption?.reset" class="config-footer">
          <a-button
            v-if="currentOption?.submit"
            type="primary"
            :loading="waitResponse"
            :disabled="Boolean(loading) || Boolean(loadError) || Boolean(submitDisabled)"
            @click="submit"
          >
            {{ $t('submit') }}
          </a-button>
          <a-button
            v-if="currentOption?.reset"
            :disabled="waitResponse || Boolean(loading) || Boolean(loadError)"
            @click="reset"
          >
            {{ $t('reset') }}
          </a-button>
        </footer>
      </a-spin>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { message } from 'ant-design-vue'
import { PRIMARY_COLOR } from '@/base/constants'

const props = defineProps<{
  activeIndex?: number
  loading?: boolean
  loadError?: string
  submitDisabled?: boolean
  options: {
    list: {
      key: String
      title: String
      form: {}
      ext?: {
        title: string
        fun: Function
      }
      submit: Function | any
      reset: Function | any
    }[]
    current: number[]
  }
}>()

const emit = defineEmits<{
  (e: 'update:activeIndex', index: number): void
  (e: 'change', index: number, key: string): void
  (e: 'retry'): void
}>()

const { t } = useI18n()
const primaryColor = PRIMARY_COLOR
const internalIndex = ref(props.activeIndex ?? props.options.current?.[0] ?? 0)
watch(
  () => props.activeIndex,
  (val) => {
    if (typeof val === 'number') {
      internalIndex.value = val
    }
  }
)
watch(
  () => props.options.current?.[0],
  (val) => {
    if (typeof props.activeIndex !== 'number' && typeof val === 'number') {
      internalIndex.value = val
    }
  }
)

const activeIndex = computed(() =>
  typeof props.activeIndex === 'number' ? props.activeIndex : internalIndex.value
)
const currentOption: any = computed(() => {
  return props.options.list[activeIndex.value] ?? props.options.list[0]
})

const __config_form: any = ref(null)
const waitResponse = ref(false)

function selectOption(index: number) {
  internalIndex.value = index
  emit('update:activeIndex', index)
  const key = String(props.options.list[index]?.key ?? '')
  emit('change', index, key)
}

async function submit() {
  if (props.loading || props.loadError || props.submitDisabled) {
    return
  }
  waitResponse.value = true
  try {
    await __config_form.value?.validate()
  } catch (e: any) {
    const detail = e?.errorFields?.[0]?.errors?.[0] || e?.message || String(e)
    message.error(`${t('configPage.submitFormCheckFailed')}: ${detail}`)
    waitResponse.value = false
    return
  }

  try {
    const cur = currentOption.value
    await cur.submit(cur.form)
    message.success(t('configPage.submitSuccess'))
  } catch (e: any) {
    message.error(`${t('configPage.submitServerFailed')}: ${e?.message || e}`)
  } finally {
    waitResponse.value = false
  }
}

function reset() {
  currentOption.value.reset(currentOption.value.form)
}
</script>

<style lang="less" scoped>
.config-workbench {
  display: flex;
  min-height: 360px;
  background: #ffffff;
  border: 1px solid #eef0f4;
  border-radius: 10px;
  overflow: hidden;
}

.config-sidebar {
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
  height: 46px;
  padding: 0 16px;
  border-bottom: 1px solid #eef0f4;
}

.sidebar-title {
  font-size: 13.5px;
  font-weight: 600;
  color: #1f2937;
}

.item-count {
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

.config-nav-list {
  list-style: none;
  margin: 0;
  padding: 8px;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.config-nav-item {
  width: 100%;
  display: flex;
  align-items: center;
  gap: 10px;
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

    .nav-indicator {
      background: v-bind('primaryColor');
    }
  }
}

.nav-indicator {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: #cbd5e1;
  flex-shrink: 0;
  transition: background-color 0.15s ease;
}

.nav-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.config-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;

  :deep(.ant-spin-nested-loading),
  :deep(.ant-spin-container) {
    flex: 1;
    display: flex;
    flex-direction: column;
  }
}

.config-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  height: 46px;
  padding: 0 20px;
  background: #fafbfc;
  border-bottom: 1px solid #eef0f4;
}

.config-title {
  margin: 0;
  font-size: 14.5px;
  font-weight: 600;
  color: #1f2937;
}

.config-body {
  flex: 1;
  padding: 24px 24px 12px;
  min-height: 220px;
}

.config-load-error {
  margin-bottom: 16px;
}

.config-form {
  width: 100%;

  :deep(.ant-form-item-label > label) {
    color: #334155;
    font-weight: 500;
  }
}

.config-footer {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 14px 24px;
  border-top: 1px solid #f1f5f9;
  background: #fafbfc;
}

@media (max-width: 768px) {
  .config-workbench {
    flex-direction: column;
  }

  .config-sidebar {
    width: 100%;
    border-right: none;
    border-bottom: 1px solid #eef0f4;
  }

  .config-nav-list {
    flex-direction: row;
    flex-wrap: wrap;
  }

  .config-nav-item {
    width: auto;
  }
}
</style>
