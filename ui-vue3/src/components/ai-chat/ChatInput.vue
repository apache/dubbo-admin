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
    <div class="mt-2">
      <div class="relative">
        <div
          class="flex w-full rounded-lg border border-gray-200 bg-white shadow-lg transition-all duration-200 hover:shadow-xl focus-within:border-blue-400 focus-within:ring-4 focus-within:ring-blue-100"
        >
          <textarea
            ref="inputRef"
            v-model="inputMessage"
            @keydown="handleKeyDown"
            rows="1"
            class="block w-full resize-none rounded-lg border-0 bg-transparent px-4 py-3 text-gray-900 placeholder:text-gray-400 focus:outline-none focus:ring-0 sm:text-sm transition-colors duration-200 hover:bg-gray-50"
            :placeholder="labels.placeholder"
            :disabled="isLoading"
            required
          ></textarea>
          <div class="flex items-end gap-2 p-2">
            <a-button
              shape="circle"
              type="primary"
              :loading="isLoading"
              @click="sendMessage"
              class="flex h-8 w-8 items-center justify-center"
            >
              <ArrowUpOutlined v-if="!isLoading" />
            </a-button>
          </div>
        </div>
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

// 定义props
const props = withDefaults(
  defineProps<{
    messages: ChatMessage[]
    isLoading: boolean
    labels: AIChatLabels
    showHistory: boolean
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

// 监听输入消息变化并通知父组件
watch(inputMessage, (newVal) => {
  emit('update:inputMessage', newVal)
})

function validateInput(): boolean {
  if (new TextEncoder().encode(JSON.stringify(inputMessage.value)).length <= props.maxRequestBytes)
    return true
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
  // Enter can also be the user's confirmation of an IME candidate.
  if (event.isComposing || event.keyCode === 229) return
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
