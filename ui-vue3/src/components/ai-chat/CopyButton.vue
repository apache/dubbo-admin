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
    class="copy-action"
    :aria-label="label"
    :title="label"
    :class="{ copied }"
    @click="copyText"
  >
    <CheckOutlined v-if="copied" /><CopyOutlined v-else />
    <span aria-live="polite">{{ copied ? labels.copied : label }}</span>
  </button>
</template>
<script setup lang="ts">
import { ref, onBeforeUnmount } from 'vue'
import { CheckOutlined, CopyOutlined } from '@ant-design/icons-vue'
import { message as toast } from 'ant-design-vue'
import type { AIChatLabels } from './types'
const props = defineProps<{ text: string; label: string; labels: AIChatLabels }>()
const copied = ref(false)
let timer: ReturnType<typeof setTimeout> | undefined
// Internal consoles served over HTTP may not expose the Clipboard API.
function copyViaSelection(text: string) {
  const focused = document.activeElement
  const selection = document.getSelection()
  const range = selection?.rangeCount ? selection.getRangeAt(0) : undefined
  const field = document.createElement('textarea')
  field.readOnly = true
  field.value = text
  field.style.cssText = 'position:fixed;inset:0;opacity:0;pointer-events:none'
  document.body.appendChild(field)
  try {
    field.select()
    return document.execCommand('copy')
  } finally {
    field.remove()
    if (focused instanceof HTMLElement) focused.focus({ preventScroll: true })
    if (selection && range) {
      selection.removeAllRanges()
      selection.addRange(range)
    }
  }
}

async function copyText() {
  try {
    if (navigator.clipboard?.writeText) await navigator.clipboard.writeText(props.text)
    else if (!copyViaSelection(props.text)) throw new Error('Copy failed')
    copied.value = true
    clearTimeout(timer)
    timer = setTimeout(() => {
      copied.value = false
    }, 1800)
  } catch {
    toast.error(props.labels.copyFailed)
  }
}
onBeforeUnmount(() => clearTimeout(timer))
</script>
<style scoped>
.copy-action {
  margin-left: auto;
  display: inline-flex;
  gap: 5px;
  align-items: center;
  padding: 4px 9px;
  font-size: 12px;
  font-weight: 500;
  line-height: 20px;
  border-radius: 9px;
  color: #526777;
  background: #f3f6f8;
}
.copy-action:hover,
.copied {
  background: var(--tint);
  color: var(--accent);
}
</style>
