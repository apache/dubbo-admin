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
  <div
    class="flex-1 space-y-6 overflow-y-auto rounded-xl bg-white p-4 text-sm leading-6 text-slate-900 sm:text-base sm:leading-7"
    ref="messagesScrollContainer"
    style="height: calc(100vh - 200px); max-height: 90%"
  >
    <template v-if="messages.length === 0">
      <div class="flex flex-col items-center justify-center h-full gap-4">
        <h1 class="text-2xl font-bold">{{ labels.title }}</h1>
        <p class="text-gray-500">
          {{ labels.welcomeMessage }}
        </p>
        <p class="text-lg text-amber-300 font-medium">{{ labels.welcomeTagline }}</p>
        <div class="grid grid-cols-2 gap-4 w-full max-w-2xl mt-4">
          <SuggestionCard
            v-for="(suggestion, index) in suggestions"
            :key="index"
            :suggestion="suggestion"
            @click="handleSuggestionClick"
          />
        </div>
      </div>
    </template>

    <template v-else>
      <MessageItem
        v-for="msg in messages"
        :key="msg.id"
        :message="msg"
        :is-ai-thinking="isAiThinking"
        :is-loading="isLoading"
        :messages="messages"
        :labels="labels"
        :can-retry="canRetry(msg)"
        @retry-last-message="retryLastMessage"
        :md="md"
      />
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { AIChatLabels, ChatMessage, ChatSuggestion } from './types'
import MessageItem from './MessageItem.vue'
import SuggestionCard from './SuggestionCard.vue'

// 定义props
const props = defineProps<{
  messages: ChatMessage[]
  isAiThinking: boolean
  isLoading: boolean
  lastUserMessage: string
  md: any
  labels: AIChatLabels
  suggestions: ChatSuggestion[]
}>()

// 定义emits
const emit = defineEmits<{
  (e: 'retryLastMessage'): void
  (e: 'suggestionClick', suggestion: string): void
}>()

const lastMessage = computed(() => props.messages[props.messages.length - 1])

// Only the trailing error can be retried. Requiring retry state as well keeps
// historical error bubbles inert after a Session switch clears that state.
const canRetry = (message: ChatMessage) =>
  message === lastMessage.value && message.type === 'error' && Boolean(props.lastUserMessage)

// 消息滚动容器的引用
const messagesScrollContainer = ref<HTMLElement | null>(null)
let followLatest = true
watch(messagesScrollContainer, (element, _, onCleanup) => {
  if (!element) return
  element.addEventListener('scroll', trackScroll)
  onCleanup(() => element.removeEventListener('scroll', trackScroll))
})
function trackScroll() {
  const el = messagesScrollContainer.value
  if (el) followLatest = el.scrollHeight - el.scrollTop - el.clientHeight < 48
}
function scrollToBottom() {
  const el = messagesScrollContainer.value
  if (!el || !props.messages.length || !followLatest) return
  el.scrollTop = el.scrollHeight
}
watch([() => props.isAiThinking, () => props.isLoading], scrollToBottom, { flush: 'post' })
// Resume following on submit or when loading a different conversation.
// Streaming content updates must not pull a reader away from earlier messages.
watch(
  [() => props.messages.length, () => props.messages[0]?.id, () => lastMessage.value?.id],
  () => {
    followLatest = true
    scrollToBottom()
  },
  { flush: 'post' }
)

// 重试上一条消息
const retryLastMessage = () => {
  emit('retryLastMessage')
}

// 处理建议问题的点击
const handleSuggestionClick = (suggestion: string) => {
  emit('suggestionClick', suggestion)
}

// 定义暴露给父组件的方法
// Snapshot before Vue patches the list. Reconciling this conversation
// may add a row from another tab or remove a retry placeholder.
function captureReadingPosition() {
  const el = messagesScrollContainer.value
  if (!el || followLatest) return
  const top = el.scrollTop
  return () => {
    if (messagesScrollContainer.value !== el) return
    followLatest = false
    el.scrollTop = top
  }
}

defineExpose({
  captureReadingPosition,
  scrollToBottom
})
</script>
