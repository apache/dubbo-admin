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
  <div class="__container_layout_bread">
    <a-breadcrumb class="da-breadcrumb">
      <a-breadcrumb-item v-for="r in routes" :key="r.name">{{ $t(r.name) }}</a-breadcrumb-item>
      <a-breadcrumb-item v-if="entityLabel" class="da-breadcrumb-entity">
        <span class="da-mono">{{ entityLabel }}</span>
      </a-breadcrumb-item>
    </a-breadcrumb>
  </div>
</template>

<script setup lang="ts">
import { useRoute } from 'vue-router'
import { computed } from 'vue'

const route = useRoute()

const entityLabel = computed(() => {
  const val = route.params?.pathId || route.params?.name || route.params?.ruleName
  if (!val || val === '_tmp') return ''
  return Array.isArray(val) ? val[0] : String(val)
})

const routes = computed(() => {
  return route.matched.slice(1).map((x) => ({
    name: x.name as string
  }))
})
</script>
<style lang="less" scoped>
.__container_layout_bread {
  padding: 12px 20px 0;
  flex-shrink: 0;

  .da-breadcrumb {
    font-size: 12.5px;

    :deep(.ant-breadcrumb-link) {
      color: var(--da-text-muted);
    }

    :deep(li:last-child .ant-breadcrumb-link) {
      color: var(--da-text-primary);
      font-weight: 500;
    }

    :deep(.ant-breadcrumb-separator) {
      color: var(--da-text-faint);
      margin-inline: 6px;
    }
  }
}
</style>
