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
  <div class="memory-toolbar">
    <a-alert v-if="error" :message="error" type="warning" show-icon>
      <template #action>
        <a-button size="small" @click="load">{{ t('aiMemory.refresh') }}</a-button>
      </template>
    </a-alert>
    <div class="context-row">
      <div class="picker" :class="{ selected: modelValue.projectRef }">
        <FolderOpenOutlined />
        <a-select
          :value="modelValue.projectRef"
          data-testid="chat-project"
          :aria-label="t('aiMemory.project')"
          :placeholder="t('aiMemory.project')"
          allow-clear
          :disabled="!available"
          :bordered="false"
          @update:value="updateProject"
        >
          <a-select-option
            v-for="project in options.projects"
            :key="project.id"
            :value="project.id"
            >{{ project.id }}</a-select-option
          >
        </a-select>
      </div>
      <div class="picker" :class="{ selected: modelValue.taskType }">
        <ProfileOutlined />
        <a-select
          :value="modelValue.taskType"
          data-testid="chat-task"
          :aria-label="t('aiMemory.task')"
          :placeholder="t('aiMemory.task')"
          allow-clear
          :disabled="!available"
          :bordered="false"
          @update:value="updateTask"
        >
          <a-select-option v-for="task in options.task_types" :key="task" :value="task">{{
            t(`aiMemory.tasks.${task}`)
          }}</a-select-option>
        </a-select>
      </div>
      <a-tooltip :title="t('aiMemory.selectionHint')" :trigger="['hover', 'focus', 'click']">
        <button class="hint" type="button" :aria-label="t('aiMemory.selectionHint')">
          <InfoCircleOutlined />
        </button>
      </a-tooltip>
      <button
        type="button"
        class="manage"
        data-testid="manage-memory"
        :title="t('aiMemory.title')"
        :aria-label="t('aiMemory.title')"
        @click="panelOpen = true"
      >
        <BookOutlined /><span>{{ t('aiMemory.title') }}</span>
      </button>
    </div>
    <MemoryPanel :open="panelOpen" :options="options" @close="panelOpen = false" />
  </div>
</template>
<script setup lang="ts">
import { ref, watch } from 'vue'
import {
  BookOutlined,
  FolderOpenOutlined,
  InfoCircleOutlined,
  ProfileOutlined
} from '@ant-design/icons-vue'
import { useI18n } from 'vue-i18n'
import {
  aiMemoryService,
  type MatchContext,
  type MemoryOptions,
  type TaskType
} from '@/api/service/aiMemory'
import { errorKey } from './model'
import MemoryPanel from './MemoryPanel.vue'
const props = defineProps<{ modelValue: MatchContext; active: boolean }>()
const emit = defineEmits<{ (event: 'update:modelValue', value: MatchContext): void }>()
const { t } = useI18n()
const options = ref<MemoryOptions>({ projects: [], task_types: [] })
const panelOpen = ref(false)
const error = ref('')
const available = ref(false)
let revision = 0
watch(
  () => props.active,
  (active) => {
    if (active) void load()
    else {
      revision++
      panelOpen.value = false
    }
  },
  { immediate: true }
)
function update(value: MatchContext) {
  emit('update:modelValue', { ...props.modelValue, ...value })
}
function updateProject(projectRef?: string) {
  update({ projectRef })
}
function updateTask(taskType?: TaskType) {
  update({ taskType })
}
async function load() {
  const current = ++revision
  available.value = false
  error.value = ''
  try {
    const result = await aiMemoryService.options()
    if (current !== revision) return
    options.value = result
    available.value = true
    if (
      props.modelValue.projectRef &&
      !result.projects.some((p) => p.id === props.modelValue.projectRef)
    )
      emit('update:modelValue', {})
  } catch (cause) {
    if (current !== revision) return
    options.value = { projects: [], task_types: [] }
    emit('update:modelValue', {})
    error.value = t(errorKey(cause))
  }
}
</script>
<style scoped lang="less">
.memory-toolbar {
  flex: 1;
  min-width: 0;
  .ant-alert {
    margin-bottom: 8px;
    font-size: 12px;
  }
}
.context-row {
  display: flex;
  align-items: center;
  min-height: 36px;
  gap: 7px;
  color: #526676;
}
.picker,
.manage {
  border-radius: 10px;
  background: #f3f6f8;
  height: 34px;
  display: flex;
  align-items: center;
  &:hover {
    color: var(--accent, #067961);
    background-color: var(--tint, #e6f7f2);
  }
}
.picker {
  position: relative;
  min-width: 0;
  max-width: 33%;
  transition: background-color 0.15s;
  &.selected {
    color: var(--accent, #067961);
    background: var(--tint, #e6f7f2);
  }
  > .anticon {
    position: absolute;
    left: 10px;
    font-size: 16px;
    pointer-events: none;
  }
  :deep(.ant-select) {
    color: inherit;
    width: 100%;
    min-width: 0;
    font-size: 13px;
    .ant-select-selector {
      padding: 0 9px 0 32px;
    }
    .ant-select-selection-placeholder {
      color: inherit;
    }
    .ant-select-arrow {
      color: currentColor;
      opacity: 0.75;
      font-size: 11px;
    }
    .ant-select-clear {
      background: #e6f7f2;
    }
  }
  &:focus-within {
    outline: 2px solid var(--accent, #067961);
  }
}
.manage {
  gap: 6px;
  flex: none;
  justify-content: center;
  padding-inline: 10px;
  font-size: 13px;
  .anticon {
    font-size: 16px;
  }
}
.hint {
  flex: none;
  width: 22px;
  height: 32px;
  color: #718695;
  &:hover {
    color: var(--accent, #067961);
  }
}
@container (max-width: 510px) {
  .context-row {
    gap: 4px;
  }
  .manage {
    width: 34px;
    padding: 0;
    gap: 0;
  }
  .manage > span:last-child {
    display: none;
  }
  .picker {
    max-width: 40%;
    > .anticon {
      left: 7px;
      font-size: 14px;
    }
    :deep(.ant-select) {
      font-size: 12px;
      .ant-select-selector {
        padding: 0 6px 0 26px;
      }
      .ant-select-arrow,
      .ant-select-clear {
        inset-inline-end: 7px;
      }
    }
  }
}
@container (max-width: 346px) {
  .picker > .anticon {
    display: none;
  }
  .picker :deep(.ant-select .ant-select-selector) {
    padding-left: 7px;
  }
}
@media (max-height: 340px) {
  .memory-toolbar .ant-alert {
    margin-bottom: 2px;
    padding: 2px 4px;
    font-size: 11px;
    line-height: 1.2;
    :deep(.ant-alert-action) {
      margin-inline-start: 4px;
    }
  }
}
</style>
