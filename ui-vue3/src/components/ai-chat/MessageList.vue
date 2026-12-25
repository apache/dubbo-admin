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
  <div class="chat-scroll" ref="messagesScrollContainer">
    <div v-if="!messages.length" class="welcome">
      <WelcomeIllustration class="illustration" />
      <h3>{{ labels.welcomeMessage }}</h3>
      <p>{{ labels.welcomeTagline }}</p>
      <div v-if="suggestions.length" class="question-tools">
        <strong>{{ labels.questions }}</strong>
        <button
          v-if="suggestions.length > pageSize"
          type="button"
          class="next-questions"
          @click="nextQuestions"
        >
          <SyncOutlined />{{ labels.moreQuestions }}
        </button>
      </div>
      <div v-if="suggestions.length" class="questions" aria-live="polite">
        <SuggestionCard
          v-for="suggestion in visibleQuestions"
          :key="suggestion.title"
          :suggestion="suggestion"
          :selected="draft === suggestion.content"
          :disabled="isLoading"
          @click="handleSuggestionClick"
        />
      </div>
    </div>
    <div v-else class="transcript" role="log" :aria-label="labels.title" :aria-busy="isAiThinking">
      <MessageItem
        v-for="(msg, index) in messages"
        :key="msg.id"
        :message="msg"
        :streaming="isAiThinking && index === messages.length - 1"
        :is-loading="isLoading"
        :labels="labels"
        :can-retry="canRetry(msg)"
        @retry-last-message="retryLastMessage"
        :md="md"
      />
      <div v-if="canFollowUp" class="follow-ups" role="group" :aria-label="labels.followUp">
        <span>{{ labels.followUp }}</span>
        <button
          v-for="item in followUps"
          :key="item.title"
          type="button"
          :title="item.content"
          :class="{ selected: item.content === draft }"
          @click="emit('suggestionClick', item.content)"
        >
          <template v-if="typeof item.icon === 'string'">{{ item.icon }}</template>
          <component v-else :is="item.icon" />
          {{ item.title }}
        </button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { AIChatLabels, ChatMessage, ChatSuggestion } from './types'
import MessageItem from './MessageItem.vue'
import SuggestionCard from './SuggestionCard.vue'
import { SyncOutlined } from '@ant-design/icons-vue'
import type MarkdownIt from 'markdown-it'
import WelcomeIllustration from './WelcomeIllustration.vue'

const props = defineProps<{
  messages: ChatMessage[]
  isAiThinking: boolean
  isLoading: boolean
  lastUserMessage: string
  md: MarkdownIt
  labels: AIChatLabels
  suggestions: ChatSuggestion[]
  followUps?: ChatSuggestion[]
  draft?: string
}>()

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

const pageSize = 4
const offset = ref(0)
const visibleQuestions = computed(() =>
  props.suggestions.slice(offset.value, offset.value + pageSize)
)
function nextQuestions() {
  offset.value = offset.value + pageSize < props.suggestions.length ? offset.value + pageSize : 0
}
watch(
  () => props.suggestions,
  () => {
    offset.value = 0
  }
)

const canFollowUp = computed(() => {
  const last = lastMessage.value
  return (
    !!props.followUps?.length &&
    !props.isLoading &&
    !props.isAiThinking &&
    last?.role === 'assistant' &&
    (!last.type || last.type === 'normal') &&
    !!last.content.trim()
  )
})

// 定义暴露给父组件的方法
defineExpose({
  scrollToBottom
})
</script>

<style scoped lang="less">
.chat-scroll {
  display: flex;
  flex-direction: column;
  overflow-y: auto;
  overflow-x: hidden;
  overscroll-behavior: contain;
  flex: 1;
  min-height: 0;
  padding: 24px var(--gutter);
  scrollbar-width: thin;
  scrollbar-color: #cfdbdf transparent;
}
.chat-scroll:has(.welcome) {
  background: radial-gradient(ellipse 78% 56% at 50% 16%, #e8faf5, transparent 96%);
}
.welcome {
  position: relative;
  text-align: center;
  margin: auto 0;
  isolation: isolate;
  &::before {
    position: absolute;
    content: '';
    top: -46px;
    inset-inline: 0;
    height: 210px;
    z-index: -1;
    pointer-events: none;
    background-image: radial-gradient(#95d4c7 1px, transparent 1px);
    background-size: 15px 15px;
    mask-image: radial-gradient(ellipse at center, transparent 12%, #0006 35%, transparent 72%);
  }
  .illustration {
    display: block;
    width: 178px;
    margin: 0 auto 14px;
  }
  h3 {
    margin: 0;
    color: var(--ink);
    font-size: 26px;
    line-height: 1.4;
    letter-spacing: -0.5px;
    font-weight: 650;
  }
  p {
    font-size: 14px;
    color: var(--muted);
    margin: 8px 0 0;
  }
}
.question-tools,
.next-questions,
.follow-ups,
.follow-ups button {
  display: flex;
  align-items: center;
}
.question-tools {
  justify-content: space-between;
  margin: 30px 0 10px;
  strong {
    font-size: 14px;
    font-weight: 600;
  }
}
.next-questions {
  gap: 6px;
  padding: 6px 10px;
  margin-right: -6px;
  font-size: 13px;
  border-radius: 9px;
  color: var(--muted);
  &:hover {
    background: var(--tint);
    color: var(--accent);
  }
}
.questions {
  display: grid;
  gap: 12px;
  grid-template-columns: repeat(2, minmax(0, 1fr));
}
.transcript {
  display: flex;
  flex-direction: column;
  gap: 24px;
}
.follow-ups {
  flex-wrap: wrap;
  gap: 8px;
  color: var(--muted);
  font-size: 13px;
  > span {
    margin-right: 4px;
  }
  button {
    gap: 6px;
    height: 34px;
    border: 1px solid #dce8e9;
    color: #365361;
    padding-inline: 12px;
    border-radius: 18px;
    .anticon {
      color: var(--accent);
      font-size: 15px;
    }
    &:hover,
    &.selected {
      background: var(--tint);
      border-color: #9edbcb;
      color: var(--accent);
    }
  }
}
@container (max-width: 510px) {
  .chat-scroll {
    padding: 16px;
  }
  .welcome {
    h3 {
      font-size: 22px;
    }
    .illustration {
      width: 126px;
      margin-bottom: 8px;
    }
    p {
      font-size: 13px;
      margin-top: 6px;
    }
  }
  .questions {
    gap: 9px;
    grid-template-columns: 1fr;
  }
  .question-tools {
    margin: 15px 0 7px;
  }
  .follow-ups {
    gap: 6px;
    > span {
      display: none;
    }
    button {
      padding-inline: 9px;
      font-size: 12px;
      gap: 4px;
    }
  }
}
@media (max-height: 730px) {
  .welcome .illustration {
    width: 108px;
    margin-bottom: 6px;
  }
  .question-tools {
    margin-top: 12px;
  }
}
</style>
