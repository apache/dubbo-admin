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
    class="remove-action"
    :class="{ compact: iconOnly }"
    :aria-label="label"
    :title="iconOnly ? label : undefined"
    :aria-haspopup="hasDialog || chatDeleteDialog ? 'dialog' : undefined"
  >
    <TrashIcon />
    <span :class="{ 'sr-only': iconOnly }">{{ label }}</span>
  </button>
</template>

<script setup lang="ts">
import { inject } from 'vue'
import TrashIcon from './TrashIcon.vue'

// The drawer opts in for its conversation actions when it owns a confirmation dialog.
const chatDeleteDialog = inject('aiChatDeleteDialog', false)
defineProps<{ label: string; iconOnly?: boolean; hasDialog?: boolean }>()
</script>

<style scoped lang="less">
.remove-action {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
  gap: 7px;
  min-height: 34px;
  padding: 6px 12px;
  border-radius: 11px;
  border: none;
  background: #fff1ed;
  color: #ad4032;
  cursor: pointer;
  font-size: 13px;
  font-weight: 550;
  line-height: 1.35;
  transition:
    background-color 0.16s,
    color 0.16s;
  svg {
    font-size: 17px;
    flex: none;
  }
  &.compact {
    width: 36px;
    height: 36px;
    padding: 0;
    svg {
      font-size: 18px;
    }
  }
  &:not(:disabled):hover {
    background: #ffe3db;
    color: #942e21;
  }
  &:not(:disabled):active {
    background: #ffd7cb;
  }
  &:focus-visible {
    outline: 2px solid #bb4434;
    outline-offset: 2px;
  }
  &:disabled {
    opacity: 0.48;
    cursor: not-allowed;
  }
  @media (prefers-reduced-motion: no-preference) {
    :deep(.lid) {
      transform-origin: 4px 6px;
      transition: transform 0.18s ease;
    }
    &:not(:disabled):is(:hover, :focus-visible) :deep(.lid) {
      transform: rotate(-11deg);
    }
  }
}
</style>
