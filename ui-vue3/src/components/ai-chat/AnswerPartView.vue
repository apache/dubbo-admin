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
  <component v-if="part.type === 'container'" :is="part.tag" :start="part.start">
    <AnswerPartView
      v-for="(child, index) in part.children"
      :key="index"
      :part="child"
      :labels="labels"
    />
  </component>
  <section v-else-if="part.type === 'code'" class="snippet">
    <div class="snippet-title">
      <CodeOutlined />{{ part.language || labels.code }}
      <CopyButton :text="part.source" :label="labels.copyCode" :labels="labels" />
    </div>
    <div class="snippet-body" v-html="part.html" />
  </section>
  <div v-else v-html="part.html" />
</template>

<script setup lang="ts">
import { CodeOutlined } from '@ant-design/icons-vue'
import CopyButton from './CopyButton.vue'
import type { AnswerPart } from './answerBlocks'
import type { AIChatLabels } from './types'

defineProps<{ part: AnswerPart; labels: AIChatLabels }>()
</script>

<style scoped lang="less">
.snippet {
  margin: 14px 0;
  border-radius: 14px;
  border: 1px solid var(--line);
  overflow: hidden;
  min-width: 0;
  .snippet-title {
    display: flex;
    flex-wrap: wrap;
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
  .snippet-body :deep(pre) {
    margin: 0;
  }
  .snippet-body :deep(pre code) {
    border: none;
    border-radius: 0;
    overflow-x: auto;
  }
}
</style>
