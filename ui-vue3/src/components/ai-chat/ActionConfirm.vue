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
  <a-modal
    class="ai-action-confirm"
    :open="open"
    :width="410"
    :closable="false"
    :destroy-on-close="true"
    :footer="null"
    :mask-closable="false"
    :keyboard="!busy"
    centered
    @cancel="!busy && emit('cancel')"
  >
    <template #title>
      <span class="heading">
        <span class="symbol" :class="{ neutral }">
          <PoweroffOutlined v-if="neutral" />
          <TrashIcon v-else />
        </span>
        {{ title }}
      </span>
    </template>
    <p class="description">{{ description }}</p>
    <div v-if="preview" class="preview">{{ preview }}</div>
    <div class="choices">
      <button type="button" data-testid="cancel-action" :disabled="busy" @click="emit('cancel')">
        {{ cancelText }}
      </button>
      <button
        type="button"
        class="proceed"
        :class="{ neutral }"
        data-testid="confirm-action"
        :disabled="busy"
        @click="emit('confirm')"
      >
        <LoadingOutlined v-if="busy" />
        {{ confirmText }}
      </button>
    </div>
  </a-modal>
</template>

<script setup lang="ts">
import { Modal as AModal } from 'ant-design-vue'
import { LoadingOutlined, PoweroffOutlined } from '@ant-design/icons-vue'
import TrashIcon from './TrashIcon.vue'

defineProps<{
  open: boolean
  busy: boolean
  title: string
  description: string
  preview?: string
  confirmText: string
  cancelText: string
  // Memory toggles use the power icon and a non-destructive confirmation.
  neutral?: boolean
}>()
const emit = defineEmits<{ (e: 'cancel'): void; (e: 'confirm'): void }>()
</script>

<style scoped lang="less">
:global(.ai-action-confirm .ant-modal-content) {
  padding: 24px;
  border-radius: 21px;
  box-shadow: 0 16px 64px #13293533;
}
.heading {
  display: flex;
  align-items: center;
  gap: 12px;
  font-size: 18px;
  line-height: 1.4;
  font-weight: 650;
  color: #142d3c;
}
.symbol {
  display: grid;
  flex: none;
  place-items: center;
  width: 42px;
  height: 42px;
  color: #be4230;
  border-radius: 14px;
  font-size: 23px;
  background: #ffede7;
  &.neutral {
    color: #077761;
    background: #e4f6f1;
  }
}
.description {
  margin: 16px 0 0;
  color: #4a6070;
  font-size: 14px;
  line-height: 1.7;
}
.preview {
  margin-top: 12px;
  padding: 11px 14px;
  background: #f4f7f8;
  border-radius: 11px;
  color: #263f4e;
  font-size: 13px;
  line-height: 1.6;
  overflow-wrap: anywhere;
  max-height: 6.5em;
  overflow: auto;
  white-space: pre-wrap;
}
.choices {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: 10px;
  margin-top: 24px;
  button {
    min-height: 38px;
    padding: 7px 18px;
    display: inline-flex;
    justify-content: center;
    align-items: center;
    gap: 7px;
    border-radius: 11px;
    background: #eef3f5;
    color: #344f5f;
    font-weight: 550;
    cursor: pointer;
    transition: filter 0.15s;
    &:not(:disabled):hover {
      filter: brightness(0.95);
    }
    &:not(:disabled):active {
      filter: brightness(0.9);
    }
    &:focus-visible {
      outline: 2px solid #314d5c;
      outline-offset: 2px;
    }
    &:disabled {
      cursor: wait;
      opacity: 0.68;
    }
  }
  .proceed {
    background: #c64130;
    color: white;
    box-shadow: 0 2px 4px #8831261a;
    &.neutral {
      background: #07836b;
    }
  }
}
</style>
