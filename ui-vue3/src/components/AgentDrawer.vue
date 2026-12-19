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
    :format-error="formatError"
    :labels="labels"
    :suggestions="suggestions"
    :follow-ups="followUps"
    @request-accepted="consumeAcceptedMatchContext"
    @session-changed="matchContext = {}"
  >
    <template #context>
      <MemoryMatchSelector v-model="matchContext" :active="localOpen" />
    </template>
  </AiChatDrawer>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  ApiOutlined,
  BranchesOutlined,
  ClockCircleOutlined,
  ControlOutlined,
  DeploymentUnitOutlined,
  SyncOutlined,
  RocketOutlined,
  DashboardOutlined,
  CheckCircleOutlined,
  FileSearchOutlined,
  CodeOutlined
} from '@ant-design/icons-vue'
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

const labels = computed<Partial<AIChatLabels>>(() =>
  Object.fromEntries(Object.keys(DEFAULT_AI_CHAT_LABELS).map((key) => [key, t('aiChat.' + key)]))
)

const examples = [
  { key: 'timeout', icon: ClockCircleOutlined, iconColor: 'teal' },
  { key: 'discovery', icon: ApiOutlined, iconColor: 'blue' },
  { key: 'routing', icon: BranchesOutlined, iconColor: 'purple' },
  { key: 'config', icon: ControlOutlined, iconColor: 'amber' },
  { key: 'distribution', icon: DeploymentUnitOutlined, iconColor: 'blue' },
  { key: 'retry', icon: SyncOutlined, iconColor: 'purple' },
  { key: 'rollout', icon: RocketOutlined, iconColor: 'amber' },
  { key: 'pool', icon: DashboardOutlined, iconColor: 'teal' }
]
const followUpExamples = [
  { key: 'verify', icon: CheckCircleOutlined },
  { key: 'logs', icon: FileSearchOutlined },
  { key: 'example', icon: CodeOutlined }
]

function prompts(
  group: string,
  items: (Pick<ChatSuggestion, 'icon' | 'iconColor'> & { key: string })[]
) {
  return computed<ChatSuggestion[]>(() =>
    items.map(({ key, ...icon }) => ({
      ...icon,
      title: t('aiChat.' + group + '.' + key + '.title'),
      content: t('aiChat.' + group + '.' + key + '.content')
    }))
  )
}
const suggestions = prompts('suggestions', examples)
const followUps = prompts('followUps', followUpExamples)

const collectMatchContext = (): AIChatRequestContext => ({
  matchContext: { ...matchContext.value }
})
const consumeAcceptedMatchContext = (context: unknown) => {
  const accepted = (context as AIChatRequestContext | undefined)?.matchContext
  if (!accepted) return
  if (
    accepted.projectRef === matchContext.value.projectRef &&
    accepted.taskType === matchContext.value.taskType
  ) {
    matchContext.value = {}
  }
}

watch(
  () => props.agentDrawerOpen,
  (open) => {
    localOpen.value = open
    if (!open) matchContext.value = {}
  },
  { immediate: true }
)

watch(localOpen, (open) => {
  emit('update:agentDrawerOpen', open)
})
</script>
