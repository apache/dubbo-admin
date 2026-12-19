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
  <div v-if="message.role === 'user'" class="question-bubble">{{ message.content }}</div>
  <div v-else-if="message.type === 'error'" class="failure" role="alert">
    <strong><ExclamationCircleOutlined /> {{ labels.errorTitle }}</strong>
    <p>{{ message.content }}</p>
    <a-button v-if="canRetry" size="small" @click="emit('retryLastMessage')" :loading="isLoading">
      <RedoOutlined v-if="!isLoading" />{{ labels.retry }}
    </a-button>
  </div>
  <article v-else-if="message.content || streaming" class="answer">
    <div class="byline">
      <ChatMark />{{ labels.title }}
      <CopyButton v-if="!streaming" :text="message.content" :label="labels.copy" :labels="labels" />
    </div>
    <div v-if="message.content" class="markdown-body">
      <div v-if="streaming" class="prose" v-html="md.render(message.content)" />
      <template v-else>
        <template v-for="(block, index) in blocks" :key="index">
          <AnswerChecklist
            v-if="block.type === 'checklist'"
            :items="block.items"
            :labels="labels"
          />
          <section v-else-if="block.type === 'code'" class="snippet">
            <div class="snippet-title">
              <CodeOutlined />{{ block.language || labels.code }}
              <CopyButton :text="block.source" :label="labels.copyCode" :labels="labels" />
            </div>
            <div class="prose" v-html="block.html" />
          </section>
          <div v-else class="prose" v-html="block.html" />
        </template>
      </template>
    </div>
    <div v-if="streaming" class="progress" role="status">
      <span v-if="!message.content">{{ labels.thinking }}</span>
      <i /><i /><i />
    </div>
  </article>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { CodeOutlined, ExclamationCircleOutlined, RedoOutlined } from '@ant-design/icons-vue'
import CopyButton from './CopyButton.vue'
import AnswerChecklist from './AnswerChecklist.vue'
import { answerBlocks } from './answerBlocks'
import type MarkdownIt from 'markdown-it'
import type { AIChatLabels, ChatMessage } from './types'
import ChatMark from './ChatMark.vue'

const props = defineProps<{
  message: ChatMessage
  streaming: boolean
  isLoading: boolean
  canRetry: boolean
  md: MarkdownIt
  labels: AIChatLabels
}>()
const emit = defineEmits<{ (e: 'retryLastMessage'): void }>()
const blocks = computed(() => answerBlocks(props.md, props.message.content))
</script>

<style scoped lang="less">
.question-bubble,
.failure,
.answer {
  overflow-wrap: anywhere;
  font-size: 15px;
  line-height: 1.8;
  color: var(--ink);
}
.question-bubble {
  align-self: flex-end;
  max-width: 86%;
  border-radius: 16px 16px 4px 16px;
  padding: 10px 16px;
  background: #e2f7f0;
  white-space: pre-wrap;
}
.failure {
  border-radius: 12px;
  padding: 14px 16px;
  color: #a63731;
  background: #fff4f2;
  font-size: 14px;
  p {
    margin: 4px 0 8px;
    white-space: pre-wrap;
  }
}
.byline {
  display: flex;
  gap: 9px;
  align-items: center;
  font-size: 14px;
  font-weight: 600;
  margin-bottom: 12px;
  > svg {
    width: 26px;
  }
}
.snippet {
  margin: 14px 0;
  border-radius: 14px;
  border: 1px solid var(--line);
  overflow: hidden;
  min-width: 0;
  .snippet-title {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 7px 10px 7px 14px;
    color: #445b6b;
    background: #f0f4f7;
    font-size: 13px;
    font-weight: 600;
    .anticon {
      font-size: 16px;
    }
    .copy-action {
      background-color: white;
      flex: none;
    }
  }
  .prose :deep(pre code) {
    border: none;
    border-radius: 0;
    overflow-x: auto;
  }
}
.progress {
  display: flex;
  align-items: center;
  gap: 4px;
  font-size: 13px;
  color: var(--muted);
  min-height: 20px;
  span {
    margin-right: 3px;
  }
  i {
    border-radius: 50%;
    width: 5px;
    height: 5px;
    background: #11aa87;
  }
}
@media (prefers-reduced-motion: no-preference) {
  .progress i {
    animation: pulse-dot 1.2s infinite ease-in-out;
    &:nth-last-child(2) {
      animation-delay: 0.15s;
    }
    &:last-child {
      animation-delay: 0.3s;
    }
  }
}
@keyframes pulse-dot {
  0%,
  100% {
    opacity: 0.25;
  }
  50% {
    opacity: 1;
  }
}
.prose {
  :deep(p),
  :deep(ul),
  :deep(ol),
  :deep(pre),
  :deep(blockquote),
  :deep(table) {
    margin: 12px 0;
  }
  :deep(ul),
  :deep(ol) {
    padding-left: 1.6em;
  }
  :deep(ol) {
    list-style: decimal;
  }
  :deep(ul) {
    list-style: disc;
  }
  :deep(li) {
    margin: 6px 0;
    padding-left: 3px;
  }
  :deep(li::marker) {
    color: var(--accent);
    font-weight: 600;
  }
  :deep(h1),
  :deep(h2),
  :deep(h3),
  :deep(h4) {
    margin: 20px 0 8px;
    font-weight: 650;
    font-size: 16px;
    color: var(--ink);
  }
}
.markdown-body {
  :deep(strong) {
    font-weight: 600;
  }
  :deep(a) {
    color: var(--accent);
    text-decoration: underline;
  }
  :deep(pre),
  :deep(table) {
    display: block;
    max-width: 100%;
    overflow-x: auto;
  }
  :deep(th),
  :deep(td) {
    border: 1px solid var(--line);
    padding: 6px 10px;
  }
  :deep(th) {
    background: #f3f7f9;
  }
  :deep(blockquote) {
    border-left: 3px solid #8bd1bf;
    padding-left: 14px;
    color: var(--muted);
  }
  :deep(code) {
    font-size: 0.9em;
    background: #eff4f5;
    border-radius: 5px;
    padding: 0.15em 0.35em;
  }
  :deep(pre code) {
    display: block;
    font-size: 13px;
    line-height: 1.65;
    background: #f6f8fa;
    border: 1px solid var(--line);
    border-radius: 10px;
    padding: 14px;
  }
  :deep(img) {
    max-width: 100%;
  }
  :deep(hr) {
    border-color: var(--line);
    margin: 16px 0;
  }
}
.prose,
.markdown-body {
  > :deep(:first-child) {
    margin-top: 0;
  }
  > :deep(:last-child) {
    margin-bottom: 0;
  }
}
@container (max-width: 510px) {
  .question-bubble,
  .answer {
    font-size: 14px;
  }
}
</style>
