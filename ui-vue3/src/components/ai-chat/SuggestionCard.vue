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
  <button
    type="button"
    class="question"
    :class="[suggestion.iconColor, { selected }]"
    @click="emit('click', suggestion.content)"
  >
    <span class="question-icon" aria-hidden="true">
      <template v-if="typeof suggestion.icon === 'string'">{{ suggestion.icon }}</template>
      <component v-else :is="suggestion.icon" />
    </span>
    <strong>{{ suggestion.title }}</strong>
    <CheckOutlined v-if="selected" class="checked" />
    <ArrowUpOutlined v-else class="insert" />
    <span class="question-text">{{ suggestion.content }}</span>
  </button>
</template>

<script setup lang="ts">
import { ArrowUpOutlined, CheckOutlined } from '@ant-design/icons-vue'
import type { ChatSuggestion } from './types'

defineProps<{ suggestion: ChatSuggestion; selected?: boolean }>()
const emit = defineEmits<{ (e: 'click', suggestion: string): void }>()
</script>

<style scoped lang="less">
.question {
  --tone: #078568;
  --wash: #e5f8f1;
  --edge: #c4ebde;
  &.blue {
    --tone: #336bcd;
    --wash: #eaf2ff;
    --edge: #d6e6ff;
  }
  &.purple {
    --tone: #7454c9;
    --wash: #f0ebff;
    --edge: #e4dcfb;
  }
  &.amber {
    --tone: #b46a13;
    --wash: #fff2dc;
    --edge: #f6e4c5;
  }
  display: grid;
  position: relative;
  overflow: hidden;
  grid-template-columns: auto 1fr auto;
  grid-template-rows: auto 1fr;
  gap: 11px;
  text-align: left;
  padding: 16px;
  border: 1px solid var(--edge);
  background: linear-gradient(118deg, #ffffffc9, #ffffff40),
    linear-gradient(32deg, white 16%, var(--wash));
  box-shadow: 0 3px 8px #23415d06;
  border-radius: 16px;
  strong {
    color: var(--ink);
    align-self: center;
    font-size: 15px;
    font-weight: 600;
  }
  .insert,
  .checked {
    align-self: center;
    font-size: 16px;
    color: var(--tone);
  }
  .insert {
    transform: rotate(45deg);
  }
  &:hover:not(:disabled),
  &.selected {
    border-color: var(--tone);
    box-shadow: 0 4px 14px #1837580c;
  }
  &.selected .question-icon {
    background: var(--tone);
    color: white;
  }
}
.question-icon {
  display: grid;
  place-items: center;
  width: 35px;
  height: 35px;
  border-radius: 11px;
  font-size: 19px;
  color: var(--tone);
  background: var(--wash);
}
.question-text {
  grid-column: 1 / -1;
  font-size: 13px;
  line-height: 1.7;
  color: #526675;
  text-wrap: pretty;
}
@media (prefers-reduced-motion: no-preference) {
  .question .insert {
    transition: transform 0.15s;
  }
  .question:hover .insert {
    transform: translate(2px, -2px) rotate(45deg);
  }
}
@container (max-width: 510px) {
  .question {
    padding: 10px 12px;
    gap: 3px 10px;
    border-radius: 14px;
    strong {
      font-size: 14px;
    }
  }
  .question-icon,
  .question .insert,
  .question .checked {
    grid-row: 1 / 3;
    align-self: center;
  }
  .question .insert,
  .question .checked {
    grid-column: 3;
  }
  .question-text {
    grid-column: 2;
    line-height: 1.5;
  }
}
</style>
