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
  <div class="da-tab-slot">
    <a-tooltip v-if="tooltip" :title="tooltip">
      <span class="da-tab-slot-icon" :aria-label="tooltip">
        <NavIcon :icon="icon" />
      </span>
    </a-tooltip>
    <span v-else class="da-tab-slot-icon" aria-hidden="true">
      <NavIcon :icon="icon" />
    </span>
    <span class="da-tab-slot-title" :class="{ 'da-mono': mono }" :title="title">{{ title }}</span>
    <slot />
    <button
      v-if="copyable && valueToCopy"
      type="button"
      class="da-icon-btn"
      :title="t('copy')"
      @click="handleCopy(valueToCopy)"
    >
      <CopyOutlined />
    </button>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { message } from 'ant-design-vue'
import { CopyOutlined } from '@ant-design/icons-vue'
import NavIcon from '@/components/NavIcon.vue'
import { copyText } from '@/utils/clipboard'

const props = withDefaults(
  defineProps<{
    icon: string
    tooltip?: string
    title: string
    mono?: boolean
    copyable?: boolean
    copyValue?: string
  }>(),
  {
    tooltip: '',
    mono: true,
    copyable: false,
    copyValue: ''
  }
)

const { t } = useI18n()
const valueToCopy = computed(() => props.copyValue || props.title)

async function handleCopy(val: string) {
  try {
    await copyText(val)
    message.success(t('copySuccessfully'))
  } catch {
    message.error(t('overviewDomain.copyFailed'))
  }
}
</script>
