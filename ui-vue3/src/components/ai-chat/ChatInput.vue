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
  <div class="w-full mt-2">
    <div class="w-full flex flex-row gap-2" v-if="messages && (messages.length > 0 || showHistory)">
      <a-button
        class="flex items-center"
        style="
          background-image: linear-gradient(97deg, rgb(242, 249, 254) 0%, rgb(247, 243, 255) 100%);
        "
        data-testid="new-chat"
        :disabled="newChatDisabled ?? (!messages.length || isLoading)"
        @click="handleNewChat"
      >
        <PlusOutlined />
        {{ labels.newChat }}
      </a-button>
      <a-button
        v-if="showHistory"
        class="flex items-center"
        style="
          background-image: linear-gradient(97deg, rgb(242, 249, 254) 0%, rgb(247, 243, 255) 100%);
        "
        data-testid="chat-history"
        :disabled="isLoading"
        @click="handleViewHistory"
      >
        <ClockCircleOutlined />
        {{ labels.history }}
      </a-button>
      <DeleteButton
        data-testid="clear-chat"
        :disabled="!messages.length || isLoading"
        :label="labels.clearHistory"
        @click="clearHistory"
      />
    </div>
    <div class="composer">
      <textarea
        ref="inputRef"
        v-model="inputMessage"
        :aria-label="labels.placeholder"
        :placeholder="labels.placeholder"
        :disabled="isLoading"
        rows="2"
        @keydown="handleKeyDown"
      />
      <div class="composer-tools">
        <slot />
        <button
          class="send"
          type="button"
          :aria-label="labels.send"
          :title="labels.send"
          :disabled="isLoading || !inputMessage.trim()"
          @click="sendMessage"
        >
          <LoadingOutlined v-if="isLoading" /><ArrowUpOutlined v-else />
          <span class="send-label">{{ labels.send }}</span>
        </button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { inject, ref, type Ref, watch } from 'vue'
import { ClockCircleOutlined, PlusOutlined, ArrowUpOutlined } from '@ant-design/icons-vue'
import { message } from 'ant-design-vue'
import DeleteButton from './DeleteButton.vue'
import type { AIChatLabels, ChatMessage } from './types'
import AButton from 'ant-design-vue/es/button'
import LoadingOutlined from '@ant-design/icons-vue/LoadingOutlined'

// 定义props
const props = withDefaults(
  defineProps<{
    // Standalone inputs can own the conversation actions. The drawer has its own header.
    messages?: ChatMessage[]
    isLoading: boolean
    labels: AIChatLabels
    showHistory?: boolean
    maxRequestBytes?: number
  }>(),
  { maxRequestBytes: 8 * 1024 * 1024 }
)

// 定义emits
const emit = defineEmits<{
  (e: 'update:inputMessage', value: string): void
  (e: 'sendMessage'): void
  (e: 'handleNewChat'): void
  (e: 'handleViewHistory'): void
  (e: 'clearHistory'): void
  (e: 'keydown', event: KeyboardEvent): void
}>()

const newChatDisabled = inject<Ref<boolean> | undefined>('aiChatNewChatDisabled', undefined)

// 输入消息
const inputMessage = ref('')
const inputRef = ref<HTMLTextAreaElement | null>(null)

watch(
  inputMessage,
  (newVal) => {
    emit('update:inputMessage', newVal)
    const field = inputRef.value
    if (field) {
      field.style.height = 'auto'
      field.style.height = field.scrollHeight + 'px'
    }
  },
  { flush: 'post' }
)

function validateInput(): boolean {
  if (new TextEncoder().encode(inputMessage.value).length <= props.maxRequestBytes) return true
  message.warning(props.labels.messageTooLarge)
  return false
}

// 发送消息
const sendMessage = () => {
  if (validateInput()) emit('sendMessage')
}

// 处理新对话按钮点击
const handleNewChat = () => {
  emit('handleNewChat')
}

// 处理对话历史按钮点击
const handleViewHistory = () => {
  emit('handleViewHistory')
}

// 清空历史消息
const clearHistory = () => {
  emit('clearHistory')
}

// 处理键盘事件
const handleKeyDown = (event: KeyboardEvent) => {
  if (event.key === 'Enter' && !event.shiftKey && !validateInput()) {
    event.preventDefault()
    return
  }
  emit('keydown', event)
}

const focus = () => {
  inputRef.value?.focus()
}

// 定义暴露给父组件的属性
defineExpose({
  inputMessage,
  focus
})
</script>

<style scoped lang="less">
.composer {
  padding: 15px 13px 12px;
  border: 1px solid #cadad9;
  border-radius: 20px;
  box-shadow:
    0 6px 24px #1537480d,
    0 2px 4px #1e514805;
  background: #fff;
  transition:
    box-shadow 0.16s,
    border-color 0.16s;
  &:focus-within {
    border-color: #12a98a;
    box-shadow:
      0 0 0 3px #0cad8e19,
      0 6px 20px #2450450a;
  }
  textarea {
    display: block;
    font: inherit;
    font-size: 15px;
    color: var(--ink, #142d3c);
    line-height: 23px;
    min-height: 46px;
    max-height: min(138px, 24dvh);
    resize: none;
    width: 100%;
    padding: 0 4px;
    border: none;
    background: transparent;
    outline: none;
    &:disabled {
      cursor: wait;
    }
    &::placeholder {
      color: #7a8b98;
    }
  }
}
.composer-tools {
  display: flex;
  align-items: flex-end;
  gap: 8px;
  margin-top: 8px;
}
.send {
  margin-left: auto;
  flex: none;
  height: 36px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 7px;
  padding: 0 15px;
  border-radius: 11px;
  font-size: 13px;
  font-weight: 600;
  background: var(--primary, #07886e);
  box-shadow: 0 2px 6px #06796130;
  color: white;
  .anticon {
    font-size: 16px;
  }
  &:hover:not(:disabled) {
    background: #056d59;
  }
  &:active:not(:disabled) {
    box-shadow: inset 0 2px 4px #12372640;
  }
  &:disabled {
    color: #51867d;
    background: #e1f3ee;
    box-shadow: none;
  }
}
@container (max-width: 510px) {
  .composer {
    padding: 12px 8px 8px;
    border-radius: 16px;
  }
  .composer-tools {
    gap: 3px;
  }
  .send {
    width: 36px;
    padding: 0;
    gap: 0;
  }
  .send-label {
    display: none;
  }
}
@media (max-height: 640px) {
  .composer {
    padding-block: 8px;
  }
  .composer textarea {
    min-height: 23px;
    max-height: 15dvh;
  }
  .composer-tools {
    margin-top: 0;
  }
}
@media (max-height: 340px) {
  .composer {
    padding-block: 4px;
    textarea {
      max-height: 10dvh;
    }
  }
  .composer-tools {
    margin-top: 2px;
  }
}
</style>
