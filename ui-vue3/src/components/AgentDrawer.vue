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
  <AiChatDrawer
    v-model:open="localOpen"
    :service="aiService"
    :collect-context="collectMatchContext"
    :matches-context="matchesContext"
    :is-context-invalid="() => contextInvalidated"
    :format-error="formatError"
    :labels="labels"
    :suggestions="suggestions"
    @request-accepted="consumeAcceptedMatchContext"
    @restore-context="restoreMatchContext"
  >
    <template #context>
      <MemoryMatchSelector
        :model-value="matchContext"
        :active="localOpen"
        @update:model-value="setMatchContext"
        @invalidated="contextInvalidated = true"
      />
    </template>
  </AiChatDrawer>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { aiService } from '@/api/service/ai'
import { type AIChatRequestContext, type MatchContext } from '@/api/service/aiMemory'
import { chatErrorKey } from './ai-chat/errors'
import MemoryMatchSelector from './ai-memory/MemoryMatchSelector.vue'
import {
  AiChatDrawer,
  DEFAULT_AI_CHAT_LABELS,
  type AIChatLabels,
  type ChatSuggestion
} from './ai-chat'

const props = withDefaults(
  defineProps<{
    agentDrawerOpen?: boolean
  }>(),
  {
    agentDrawerOpen: false
  }
)

const emit = defineEmits<{
  (event: 'update:agentDrawerOpen', value: boolean): void
}>()

const localOpen = ref(props.agentDrawerOpen)
const { t } = useI18n()
const formatError = (error: unknown) => {
  const key = chatErrorKey(error)
  return key ? t(key) : undefined
}
const matchContext = ref<MatchContext>({})
const contextInvalidated = ref(false)

const labels = computed<Partial<AIChatLabels>>(() =>
  Object.fromEntries(Object.keys(DEFAULT_AI_CHAT_LABELS).map((key) => [key, t('aiChat.' + key)]))
)

const suggestions: ChatSuggestion[] = [
  {
    icon: '💡',
    iconColor: 'text-yellow-500',
    title: 'yaml编写',
    content: '请给我一个基本的nginx 部署yaml如何配置?'
  },
  {
    icon: 'ℹ️',
    iconColor: 'text-blue-500',
    title: '网络',
    content: '请解释下Deploy中的HostNetwork如何配置?'
  },
  {
    icon: '🔔',
    iconColor: 'text-purple-500',
    title: '自动应用',
    content: '请给我一个基本的nginx 部署yaml, 并部署到集群中'
  },
  {
    icon: '✅',
    iconColor: 'text-green-500',
    title: 'Yaml模板',
    content: '请给我一个基本的nginx 部署yaml, 并保存为模板'
  }
]

// A selector update must not change the serialized request just because the
// user picked the two fields in a different order.
function collectMatchContext(): AIChatRequestContext {
  const { projectRef, taskType } = matchContext.value
  return { matchContext: { projectRef, taskType } }
}

function setMatchContext(value: MatchContext) {
  contextInvalidated.value = false
  matchContext.value = value
}

function restoreMatchContext(context?: unknown) {
  setMatchContext((context as AIChatRequestContext | undefined)?.matchContext ?? {})
}
function matchesContext(context: unknown) {
  const accepted = (context as AIChatRequestContext | undefined)?.matchContext
  return (
    !!accepted &&
    accepted.projectRef === matchContext.value.projectRef &&
    accepted.taskType === matchContext.value.taskType
  )
}
const consumeAcceptedMatchContext = (context: unknown) => {
  if (matchesContext(context)) matchContext.value = {}
}

watch(
  () => props.agentDrawerOpen,
  (open) => {
    localOpen.value = open
  },
  { immediate: true }
)

watch(localOpen, (open) => {
  emit('update:agentDrawerOpen', open)
})
</script>
