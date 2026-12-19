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
  <TabHeaderTitle icon="ApiOutlined" :tooltip="$t('service')" :title="serviceName" copyable>
    <span v-if="serviceGroup" class="da-meta-tag">{{ serviceGroup }}</span>
    <span v-if="serviceVersion" class="da-meta-tag da-mono">{{ serviceVersion }}</span>
  </TabHeaderTitle>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import TabHeaderTitle from '@/components/TabHeaderTitle.vue'

const route = useRoute()
const serviceName = computed(() => String(route.params?.pathId || ''))
const serviceGroup = computed(() => String(route.params?.group || ''))
const serviceVersion = computed(() => String(route.params?.version || ''))
</script>
