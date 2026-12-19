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
  <section class="checklist" :aria-label="labels.checklist">
    <div class="list-head">
      <button
        type="button"
        class="checklist-toggle"
        :aria-expanded="expanded"
        @click="expanded = !expanded"
      >
        <CheckSquareOutlined />
        <strong>{{ labels.checklist }}</strong>
        <span class="meter" aria-hidden="true"><i :style="{ width: progress + '%' }" /></span>
        <span class="counter" aria-live="polite">{{ checked.length }} / {{ items.length }}</span>
        <DownOutlined class="chevron" />
      </button>
      <button
        v-if="checked.length"
        type="button"
        class="reset"
        :title="labels.resetChecklist"
        :aria-label="labels.resetChecklist"
        @click="checked = []"
      >
        <ReloadOutlined />
      </button>
    </div>
    <ol v-show="expanded">
      <li v-for="(item, index) in items" :key="index" :class="{ done: checked.includes(index) }">
        <label>
          <input
            v-model="checked"
            type="checkbox"
            :value="index"
            :aria-labelledby="idPrefix + index"
          />
          <span class="number" aria-hidden="true">
            <CheckOutlined v-if="checked.includes(index)" />
            <template v-else>{{ index + 1 }}</template>
          </span>
        </label>
        <span :id="idPrefix + index" class="step-text" v-html="item" />
      </li>
    </ol>
  </section>
</template>
<script setup lang="ts">
import { computed, getCurrentInstance, ref, watch } from 'vue'
import {
  CheckOutlined,
  CheckSquareOutlined,
  DownOutlined,
  ReloadOutlined
} from '@ant-design/icons-vue'
import type { AIChatLabels } from './types'
const props = defineProps<{ items: string[]; labels: AIChatLabels }>()
const idPrefix = 'checklist-' + getCurrentInstance()?.uid + '-'
// UI-only state. Never add checklist progress to the message or the next request.
const checked = ref<number[]>([])
const expanded = ref(true)
const progress = computed(() =>
  props.items.length ? (checked.value.length / props.items.length) * 100 : 0
)
watch(
  () => [...props.items],
  (items, previous) => {
    checked.value = checked.value.filter((index) => items[index] === previous[index])
  }
)
</script>
<style scoped lang="less">
.checklist {
  margin-block: 14px;
  overflow: hidden;
  border: 1px solid #d9e7e5;
  border-radius: 15px;
  font-size: 14px;
  line-height: 1.75;
  box-shadow: 0 2px 6px #0e584405;
}
.list-head,
.checklist-toggle {
  display: flex;
  align-items: center;
}
.list-head {
  background: linear-gradient(100deg, #e9f8f3, #f5fbfa);
  color: var(--accent);
  button:focus-visible {
    outline-offset: -3px;
  }
}
.checklist-toggle {
  flex: 1;
  min-width: 0;
  gap: 9px;
  padding: 11px 15px;
  .anticon {
    font-size: 16px;
  }
  strong {
    font-size: 14px;
  }
  .chevron {
    font-size: 11px;
    color: #62857e;
  }
  &[aria-expanded='false'] .chevron {
    transform: rotate(-90deg);
  }
}
.meter {
  margin-left: auto;
  width: 22%;
  max-width: 94px;
  border-radius: 6px;
  background: #d7eae5;
  i {
    display: block;
    height: 5px;
    border-radius: inherit;
    background: #10aa88;
  }
}
.counter {
  font-size: 12px;
  font-variant-numeric: tabular-nums;
}
.reset {
  color: #55716e;
  border-left: 1px solid #c7ded8;
  align-self: stretch;
  display: grid;
  place-items: center;
  width: 40px;
  &:hover {
    color: var(--ink);
  }
}
ol {
  list-style: none;
  margin: 0;
  padding: 0;
}
li + li {
  border-top: 1px solid #edf1f2;
}
li {
  display: flex;
  gap: 11px;
  padding: 12px 15px;
  &:hover {
    background: #f8fbfb;
  }
}
label {
  position: relative;
  flex: none;
  align-self: flex-start;
  cursor: pointer;
}
input {
  position: absolute;
  opacity: 0;
  width: 22px;
  height: 22px;
  cursor: pointer;
}
.number {
  width: 22px;
  height: 22px;
  flex: none;
  display: grid;
  place-items: center;
  margin-top: 1px;
  font-size: 12px;
  font-weight: 600;
  color: var(--accent);
  border-radius: 7px;
  border: 1px solid #bfded6;
  background: #f3fcf9;
}
input:focus-visible + .number {
  outline: 2px solid var(--accent);
  outline-offset: 2px;
}
label:hover .number {
  border-color: var(--accent);
}
.done .number {
  color: white;
  background: var(--primary);
  border-color: var(--primary);
}
.done {
  background: #f7fcfa;
  color: #566e6b;
}
.step-text {
  min-width: 0;
}
@container (max-width: 510px) {
  .checklist-toggle,
  li {
    padding: 10px 11px;
    gap: 8px;
  }
}
</style>
