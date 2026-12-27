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
  <a-modal
    class="ai-history-panel"
    v-model:open="localVisible"
    :title="labels.historyTitle"
    :footer="null"
    :width="520"
  >
    <div class="sessions">
      <a-empty v-if="sessions.length === 0" :description="labels.emptyHistory" />
      <ul v-else>
        <li v-for="session in sessions" :key="session.session_id">
          <div
            class="flex justify-between items-center w-full"
            :data-session-id="session.session_id"
            :title="session.session_id"
            @click="loadSession(session.session_id)"
          >
            <button type="button" class="open-session">
              <CommentOutlined />
              <span class="sr-only">{{ labels.session }} #{{ session.session_id?.slice(-8) }}</span>
            </button>
            <div class="session-label">
              <div class="font-medium">
                {{ labels.session }} #{{ session.session_id?.slice(-8) }}
              </div>
              <div v-if="session.message_count != null" class="text-gray-500 text-sm">
                {{
                  session.message_count
                    ? `${labels.messageCount}: ${session.message_count}`
                    : labels.newSession
                }}
              </div>
            </div>
            <div class="flex items-center gap-3">
              <div class="text-gray-500 text-sm">
                {{ new Date(session.updated_at || session.created_at).toLocaleString() }}
              </div>
              <DeleteButton
                icon-only
                :label="labels.deleteConversation + ' #' + (session.session_id?.slice(-8) ?? '')"
                @click.stop="deleteSession(session.session_id)"
              />
            </div>
          </div>
        </li>
      </ul>
    </div>
  </a-modal>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import DeleteButton from './DeleteButton.vue'
import type { AIChatLabels, Session } from './types'
import { CommentOutlined } from '@ant-design/icons-vue'

const props = defineProps<{ visible: boolean; sessions: Session[]; labels: AIChatLabels }>()
const emit = defineEmits<{
  (e: 'update:visible', value: boolean): void
  (e: 'loadSession', sessionId: string): void
  (e: 'deleteSession', sessionId: string): void
}>()

const localVisible = ref(props.visible)
watch(
  () => props.visible,
  (visible) => (localVisible.value = visible)
)
watch(localVisible, (visible) => emit('update:visible', visible))

function loadSession(id: string) {
  emit('loadSession', id)
}

function deleteSession(id: string) {
  emit('deleteSession', id)
}
</script>

<style scoped lang="less">
:global(.ai-history-panel .ant-modal-content) {
  border-radius: 20px;
}

.sessions {
  list-style: none;
  padding: 0;
  margin: 16px 0 0;
  max-height: 60dvh;
  overflow-y: auto;
  ul {
    margin: 0;
    padding: 0;
    list-style: none;
  }
  li {
    display: flex;
    align-items: center;
    border-radius: 13px;
    border: 1px solid #e1ebeb;
    & + li {
      margin-top: 9px;
    }
    &:hover {
      background: #f4f9f8;
    }
  }
  [data-session-id] {
    position: relative;
    cursor: pointer;
    min-width: 0;
    overflow-wrap: anywhere;
    padding: 12px;
    display: flex;
    align-items: center;
    gap: 12px;
    text-align: left;
    flex: 1;
    color: #1d3441;
    .open-session {
      display: inline-flex;
      flex: none;
      &::after {
        content: '';
        position: absolute;
        inset: 0;
        border-radius: 13px;
      }
      &:focus-visible::after {
        outline: 2px solid #09997e;
        outline-offset: -2px;
      }
    }
    .remove-action {
      position: relative;
    }
    .anticon {
      font-size: 18px;
      padding: 9px;
      border-radius: 11px;
      color: #08856d;
      background: #e6f7f2;
    }
  }
  .session-label {
    flex: 1;
    min-width: 0;
  }
  .text-gray-500 {
    display: block;
    margin-top: 2px;
    color: #607182;
    font-size: 12px;
  }
}

@media (max-width: 480px) {
  .sessions [data-session-id] {
    display: grid;
    grid-template-columns: auto minmax(0, 1fr) auto;
    gap: 0 10px;
    .open-session,
    .remove-action {
      grid-row: 1 / 3;
    }
    .remove-action {
      grid-column: 3;
    }
    .session-label + div {
      display: contents;
    }
    .text-gray-500 {
      grid-column: 2;
    }
  }
}
</style>
