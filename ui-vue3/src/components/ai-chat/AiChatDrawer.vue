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
  <a-drawer
    v-model:open="localDrawerOpen"
    class="custom-class"
    :title="resolvedLabels.title"
    placement="right"
    :width="drawerWidth"
  >
    <!-- Prompt Messages Container - Modify the height according to your need -->
    <div class="flex w-full flex-col h-full">
      <!-- 使用消息列表组件 -->
      <MessageList
        :key="currentSessionId"
        ref="messageListRef"
        :messages="messages"
        :is-ai-thinking="isAiThinking"
        :is-loading="isLoading"
        :last-user-message="lastUserMessage"
        :md="md"
        :labels="resolvedLabels"
        :suggestions="suggestions"
        @retry-last-message="retryLastMessage"
        @suggestion-click="handleSuggestionClick"
      />

      <!-- Usage Information -->
      <div v-if="usageInfo" class="w-full mb-2 p-3 bg-gray-50 rounded-lg border border-gray-200">
        <div class="flex items-center justify-between">
          <div class="grid grid-cols-4 gap-x-6 gap-y-1 text-xs text-gray-600">
            <!-- Token 信息 -->
            <span class="flex items-center gap-1">
              <span class="w-2 h-2 bg-blue-400 rounded-full"></span>
              {{ resolvedLabels.inputTokens }}: {{ usageInfo?.inputTokens?.toLocaleString() || 0 }}
            </span>
            <span class="flex items-center gap-1">
              <span class="w-2 h-2 bg-green-400 rounded-full"></span>
              {{ resolvedLabels.outputTokens }}:
              {{ usageInfo?.outputTokens?.toLocaleString() || 0 }}
            </span>
            <!-- 字符信息 -->
            <!-- <span class="flex items-center gap-1">
              <span class="w-2 h-2 bg-cyan-400 rounded-full"></span>
              输入字符: {{ usageInfo?.inputCharacters?.toLocaleString() || 0 }}
            </span>
            <span class="flex items-center gap-1">
              <span class="w-2 h-2 bg-orange-400 rounded-full"></span>
              输出字符: {{ usageInfo?.outputCharacters?.toLocaleString() || 0 }}
            </span> -->
            <!-- 总计 -->
            <span class="flex items-center gap-1 font-medium">
              <span class="w-2 h-2 bg-purple-400 rounded-full"></span>
              {{ resolvedLabels.totalTokens }}: {{ usageInfo?.totalTokens?.toLocaleString() || 0 }}
            </span>
          </div>
          <button
            @click="usageInfo = null"
            class="text-gray-400 hover:text-gray-600 transition-colors ml-4"
          >
            <svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24">
              <path
                stroke-linecap="round"
                stroke-linejoin="round"
                stroke-width="2"
                d="M6 18L18 6M6 6l12 12"
              ></path>
            </svg>
          </button>
        </div>
      </div>

      <slot name="context" />

      <!-- 使用输入区域组件 -->
      <ChatInput
        ref="chatInputRef"
        :messages="messages"
        :is-loading="isLoading"
        :labels="resolvedLabels"
        :show-history="supportsHistory"
        @send-message="sendMessage"
        @handle-new-chat="handleNewChat"
        @handle-view-history="handleViewHistory"
        @clear-history="clearHistory"
        @keydown="handleKeyDown"
      />
    </div>
  </a-drawer>

  <!-- 使用会话历史模态框组件 -->
  <SessionHistoryModal
    v-if="supportsHistory"
    :visible="historyModalVisible"
    :sessions="sessions"
    :labels="resolvedLabels"
    @update:visible="handleHistoryModalVisibleUpdate"
    @load-session="loadSession"
    @delete-session="requestRemoval"
  />
  <ActionConfirm
    :open="Boolean(removal)"
    :busy="isLoading"
    :title="removal?.clearing ? resolvedLabels.clearHistory : resolvedLabels.deleteConversation"
    :description="resolvedLabels.clearHistoryConfirm"
    :preview="removal?.preview"
    :confirm-text="resolvedLabels.deleteConversation"
    :cancel-text="resolvedLabels.cancel"
    @cancel="removal = undefined"
    @confirm="confirmRemoval"
  />
</template>

<script setup lang="ts">
import {
  computed,
  ref,
  shallowRef,
  watch,
  onMounted,
  onBeforeUnmount,
  nextTick,
  provide
} from 'vue'
import { message } from 'ant-design-vue'
import { InvalidChatStream, readChatEvents, type TokenUsage } from './stream'
import MarkdownIt from 'markdown-it'
import hljs from 'highlight.js'
import 'highlight.js/styles/github.css' // 使用 GitHub 风格的代码高亮主题
import MessageList from './MessageList.vue'
import ChatInput from './ChatInput.vue'
import ActionConfirm from './ActionConfirm.vue'
import SessionHistoryModal from './SessionHistoryModal.vue'
import { generateIdempotencyKey } from '@/utils/IdempotencyUtil'
import {
  DEFAULT_AI_CHAT_LABELS,
  type AIChatLabels,
  type ChatMessage,
  type ChatService,
  type ChatSuggestion,
  type Session
} from './types'

// 初始化 markdown 解析器
const md: MarkdownIt = new MarkdownIt({
  html: false, // Escape raw HTML from untrusted model output.
  breaks: true, // 转换 \n 为 <br>
  linkify: true, // 自动转换 URL 为链接
  typographer: true, // 启用一些语言中性的替换 + 引号美化
  highlight: function (str: string, lang: string): string {
    if (lang && hljs.getLanguage(lang)) {
      try {
        return (
          '<pre class="code-block"><code class="hljs language-' +
          lang +
          '">' +
          hljs.highlight(str, { language: lang, ignoreIllegals: true }).value +
          '</code></pre>'
        )
      } catch (error) {
        console.warn('Failed to highlight code block:', error)
      }
    }
    return (
      '<pre class="code-block"><code class="hljs">' + md.utils.escapeHtml(str) + '</code></pre>'
    )
  }
})

// 定义本地响应式变量
const props = withDefaults(
  defineProps<{
    open?: boolean
    service: ChatService<unknown>
    // Must return JSON-serializable data; the drawer snapshots it for retries.
    collectContext?: () => unknown
    formatError?: (error: unknown) => string | undefined
    labels?: Partial<AIChatLabels>
    suggestions?: ChatSuggestion[]
    drawerWidth?: string | number
  }>(),
  {
    open: false,
    collectContext: undefined,
    formatError: undefined,
    labels: () => ({}),
    suggestions: () => [],
    drawerWidth: 600
  }
)

const emit = defineEmits<{
  (event: 'update:open', value: boolean): void
  (event: 'session-changed'): void
  (event: 'request-accepted', context: unknown): void
}>()

const resolvedLabels = computed<AIChatLabels>(() => ({
  ...DEFAULT_AI_CHAT_LABELS,
  ...props.labels
}))
const supportsHistory = computed(
  () =>
    Boolean(props.service.getSessions) &&
    Boolean(props.service.getSessionInfo) &&
    Boolean(props.service.deleteSession)
)

const localDrawerOpen = ref(props.open)
const messages = ref<ChatMessage[]>([])
const isLoading = ref(false)
const isAiThinking = ref(false) // AI是否正在思考（用于显示思考中的动画）
const currentSessionId = ref('')
// Only inactive drafts live here. The drawer is scoped to the signed-in user.
const drafts = new Map<string, string>()
let nextMessageId = 0
const sessions = ref<Session[]>([])
const historyModalVisible = ref(false)
let historyRevision = 0

const lastUserMessage = ref<string>('') // 保存最后一次用户消息用于重试
const lastRequestContext = shallowRef<unknown>()
const lastIdempotencyKey = ref('')
// The same logical request can be retried while the server is still finishing it.
let unfinishedReply = ''
const usageInfo = ref<TokenUsage | null>(null)
const lifetime = new AbortController()

onBeforeUnmount(() => {
  lifetime.abort()
})

// Clear retry state whenever the active conversation changes. Otherwise a stale
// message, context snapshot, or idempotency key could be replayed into a
// different Session.
function resetRetryState() {
  lastUserMessage.value = ''
  lastRequestContext.value = undefined
  lastIdempotencyKey.value = ''
  unfinishedReply = ''
}

// 子组件引用
const messageListRef = ref<InstanceType<typeof MessageList> | null>(null)
const chatInputRef = ref<InstanceType<typeof ChatInput> | null>(null)

// 节流滚动函数，避免频繁滚动影响性能
let scrollTimeout: ReturnType<typeof setTimeout> | null = null
onBeforeUnmount(() => {
  if (scrollTimeout) clearTimeout(scrollTimeout)
})
const throttledScrollToBottom = () => {
  if (scrollTimeout) return
  scrollTimeout = setTimeout(async () => {
    await scrollToBottom()
    scrollTimeout = null
  }, 100) // 100ms 节流
}

// 监听 prop 变化同步到本地变量
watch(
  () => props.open,
  (newVal) => {
    localDrawerOpen.value = newVal
  }
)

// 监听本地变量变化并触发事件通知父组件
watch(localDrawerOpen, (newVal) => {
  emit('update:open', newVal)
})

// 滚动到底部的函数
const scrollToBottom = async () => {
  await nextTick() // 确保 DOM 更新完成
  if (messageListRef.value) {
    messageListRef.value.scrollToBottom()
  }
}

// 添加错误消息气泡
const addErrorMessage = (errorText: string) => {
  const errorMessage: ChatMessage = {
    id: 'local-' + ++nextMessageId,
    content: errorText,
    role: 'assistant',
    timestamp: Date.now(),
    type: 'error'
  }
  messages.value.push(errorMessage)
}

// 监听drawer打开状态，打开时滚动到底部
watch(localDrawerOpen, async (newVal) => {
  if (newVal) {
    await scrollToBottom()
  } else {
    handleHistoryModalVisibleUpdate(false)
    removal.value = undefined
  }
})

// 创建新会话
async function createNewSession() {
  try {
    const sessionId = await props.service.createSession(lifetime.signal)
    if (lifetime.signal.aborted) return ''
    currentSessionId.value = sessionId
    messages.value = []
    return sessionId
  } catch {
    if (!lifetime.signal.aborted) message.error(resolvedLabels.value.createSessionFailed)
    return ''
  }
}

function switchSession(sessionId: string, transcript: ChatMessage[]) {
  const input = chatInputRef.value
  if (input) {
    if (input.inputMessage) drafts.set(currentSessionId.value, input.inputMessage)
    input.inputMessage = drafts.get(sessionId) ?? ''
    drafts.delete(sessionId)
  }
  currentSessionId.value = sessionId
  messages.value = transcript
  resetRequest()
}

function forgetSession() {
  if (chatInputRef.value) chatInputRef.value.inputMessage = ''
  switchSession('', [])
}

async function deleteSession(sessionId: string, clearing = false) {
  if (isLoading.value || lifetime.signal.aborted || !props.service.deleteSession) return
  isLoading.value = true
  try {
    await props.service.deleteSession(sessionId, lifetime.signal)
    if (lifetime.signal.aborted) return
    sessions.value = sessions.value.filter((item) => item.session_id !== sessionId)
    drafts.delete(sessionId)
    if (currentSessionId.value === sessionId) forgetSession()
    message.success(
      clearing ? resolvedLabels.value.historyCleared : resolvedLabels.value.sessionDeleted
    )
  } catch {
    if (!lifetime.signal.aborted) message.error(resolvedLabels.value.deleteSessionFailed)
  } finally {
    isLoading.value = false
  }
}

// 重试上一条消息
async function retryLastMessage() {
  if (!lastUserMessage.value) {
    message.warning(resolvedLabels.value.noRetryMessage)
    return
  }

  // 如果正在加载中，不允许重试
  if (isLoading.value) {
    message.warning(resolvedLabels.value.waitForResponse)
    return
  }

  // Reuse the original user-message node and discard its prior assistant/error
  // nodes. The retry keeps the same idempotency key but must not duplicate UI.
  const userIndex = [...messages.value].map((item) => item.role).lastIndexOf('user')
  if (userIndex >= 0) {
    messages.value = messages.value.slice(0, userIndex + 1)
  } else {
    // Session creation can fail before any user node was rendered. Drop the
    // trailing error bubbles so the retry does not stack another one.
    while (messages.value[messages.value.length - 1]?.type === 'error') {
      messages.value.pop()
    }
  }

  // Pass the text explicitly. Writing it into the composer would overwrite a
  // draft the user is still editing.
  await sendMessage({ retry: true, message: lastUserMessage.value })
}

interface SendOptions {
  retry?: boolean
  message?: string
}

// 发送消息并接收流式响应
async function sendMessage(options: SendOptions = {}) {
  const isRetry = options.retry === true
  // 获取输入消息
  const inputMsg = isRetry ? options.message ?? '' : chatInputRef.value?.inputMessage ?? ''

  if (!inputMsg.trim() || isLoading.value) return

  // Snapshot the JSON payload once so later page-state mutations cannot change
  // the request associated with the same idempotency key. JSON also handles
  // reactive context objects without passing Vue proxies to structuredClone.
  let context: unknown
  try {
    const collected = isRetry ? lastRequestContext.value : props.collectContext?.()
    context = isRetry || collected === undefined ? collected : JSON.parse(JSON.stringify(collected))
  } catch {
    // The request never produced a reusable identity. Do not let the error
    // bubble retry the previous conversation's key or message.
    resetRetryState()
    addErrorMessage(resolvedLabels.value.requestFailed)
    return
  }
  const idempotencyKey = isRetry ? lastIdempotencyKey.value : generateIdempotencyKey()

  if (!idempotencyKey) {
    resetRetryState()
    addErrorMessage(resolvedLabels.value.requestFailed)
    return
  }

  // 保存最后一条用户消息
  if (!isRetry) unfinishedReply = ''
  lastUserMessage.value = inputMsg
  lastRequestContext.value = context
  lastIdempotencyKey.value = idempotencyKey
  isLoading.value = true

  // 如果没有当前会话ID，先创建一个新会话
  if (!currentSessionId.value) {
    const sessionId = await createNewSession()
    if (lifetime.signal.aborted) return
    if (!sessionId) {
      addErrorMessage(resolvedLabels.value.createSessionUnavailable)
      isLoading.value = false
      return
    }
  }

  let userMessage: ChatMessage
  if (isRetry) {
    const existing = [...messages.value].reverse().find((item) => item.role === 'user')
    userMessage = existing || {
      id: 'local-' + ++nextMessageId,
      content: inputMsg,
      role: 'user',
      timestamp: Date.now()
    }
    userMessage.content = inputMsg
    if (!existing) messages.value.push(userMessage)
  } else {
    userMessage = {
      id: 'local-' + ++nextMessageId,
      content: inputMsg,
      role: 'user',
      timestamp: Date.now()
    }
    messages.value.push(userMessage)
  }

  const aiMessage: ChatMessage = {
    id: 'local-' + ++nextMessageId,
    content: '',
    role: 'assistant',
    timestamp: Date.now() + 1
  }

  // Keep the last incomplete answer visible until its replay completes.
  messages.value.push(
    unfinishedReply ? { ...aiMessage, type: 'error', content: unfinishedReply } : aiMessage
  )
  isLoading.value = true
  isAiThinking.value = true // 立即设置AI思考状态

  // 清空之前的使用情况信息
  usageInfo.value = null

  // 发送消息后滚动到底部
  await scrollToBottom()

  try {
    if (lifetime.signal.aborted) return
    // 发送消息并获取流式响应
    const stream = await props.service.sendChatMessage(
      userMessage.content,
      currentSessionId.value,
      context,
      idempotencyKey,
      lifetime.signal
    )
    if (lifetime.signal.aborted) {
      await stream.cancel()
      return
    }
    emit('request-accepted', context)
    // Clear only after the request is accepted; rejected sends keep the draft.
    if (chatInputRef.value?.inputMessage === inputMsg) {
      chatInputRef.value.inputMessage = ''
    }

    for await (const event of readChatEvents(stream, lifetime.signal)) {
      if (lifetime.signal.aborted) return
      switch (event.type) {
        case 'content_block_start':
          if (aiMessage.content) aiMessage.content += '\n\n'
          break
        case 'content_block_delta':
          if (event.delta?.type !== 'text_delta' || typeof event.delta.text !== 'string') break
          aiMessage.content += event.delta.text
          if (!unfinishedReply) {
            messages.value[messages.value.length - 1] = { ...aiMessage }
            throttledScrollToBottom()
          }
          break
        case 'message_delta':
          usageInfo.value = event.usage ?? event.final?.usage ?? usageInfo.value
          if (event.final?.degradation_reason === 'PERSISTENCE_UNAVAILABLE') {
            message.warning(resolvedLabels.value.persistenceDegraded)
          }
          break
        case 'error':
          throw new Error(
            event.error?.message || event.message || resolvedLabels.value.unknownStreamError
          )
      }
    }
    if (unfinishedReply) {
      if (!aiMessage.content.trim()) throw new InvalidChatStream()
      messages.value[messages.value.length - 1] = aiMessage
      unfinishedReply = ''
      throttledScrollToBottom()
    }
  } catch (error: any) {
    if (lifetime.signal.aborted) return
    // 处理错误响应
    const formattedError =
      error instanceof InvalidChatStream
        ? resolvedLabels.value.parseStreamError
        : props.formatError?.(error)
    let errorMessage = formattedError || resolvedLabels.value.requestFailed
    if (!formattedError && error?.response?.data) {
      // JSON 格式的错误响应，直接使用 message 字段
      errorMessage = error.response.data.message || error.response.data.error || errorMessage
    } else if (!formattedError && typeof error?.message === 'string') {
      // 普通的 Error 对象
      if (error.message.includes('Failed to fetch') || error.message.includes('NetworkError')) {
        errorMessage = resolvedLabels.value.networkError
      } else if (error.message.includes('HTTP error')) {
        errorMessage = resolvedLabels.value.serverError
      } else {
        errorMessage = error.message
      }
    }

    // Keep unfinished text in the retryable error, never in a completed assistant message.
    messages.value.pop()
    if (aiMessage.content.trim() && aiMessage.content.startsWith(unfinishedReply)) {
      unfinishedReply = aiMessage.content
    }
    addErrorMessage(unfinishedReply ? errorMessage + '\n\n' + unfinishedReply : errorMessage)
  } finally {
    isLoading.value = false
    isAiThinking.value = false
  }
}

provide(
  'aiChatDeleteDialog',
  computed(() =>
    Boolean(props.service.deleteSession && (currentSessionId.value || historyModalVisible.value))
  )
)

const removal = ref<{ id: string; clearing: boolean; preview: string }>()

function requestRemoval(id: string, clearing = false) {
  if (!id || isLoading.value || removal.value) return
  const question =
    id === currentSessionId.value && messages.value.find((item) => item.role === 'user')?.content
  removal.value = {
    id,
    clearing,
    preview: question || resolvedLabels.value.session + ' #' + id.slice(-8)
  }
}

function clearHistory() {
  if (isLoading.value || !messages.value.length) return
  if (!currentSessionId.value || !props.service.deleteSession) {
    forgetSession()
    return
  }
  requestRemoval(currentSessionId.value, true)
}

async function confirmRemoval() {
  const target = removal.value
  if (!target || isLoading.value) return
  await deleteSession(target.id, target.clearing)
  removal.value = undefined
}

// Allocate a server session only on the first send.
function handleNewChat() {
  if (isLoading.value) return
  switchSession('', [])
  chatInputRef.value?.focus()
}

async function handleViewHistory() {
  if (isLoading.value || !supportsHistory.value || !props.service.getSessions) return
  isLoading.value = true
  const revision = historyRevision
  try {
    const list = await props.service.getSessions(lifetime.signal)
    if (lifetime.signal.aborted || revision !== historyRevision) return
    sessions.value = list
      .filter((session) => session?.session_id)
      .sort(
        (a, b) =>
          Date.parse(b.updated_at || b.created_at) - Date.parse(a.updated_at || a.created_at)
      )
    historyModalVisible.value = true
  } catch {
    if (!lifetime.signal.aborted && revision === historyRevision)
      message.error(resolvedLabels.value.loadSessionFailed)
  } finally {
    isLoading.value = false
  }
}

// 处理键盘事件
function handleKeyDown(event: KeyboardEvent) {
  if (event.key === 'Enter' && !event.shiftKey) {
    event.preventDefault()
    sendMessage()
  }
}

// 处理建议问题的点击
function handleSuggestionClick(suggestion: string) {
  if (chatInputRef.value) {
    chatInputRef.value.inputMessage = suggestion
    nextTick(() => chatInputRef.value?.focus())
  }
}

// 处理会话历史模态框可见性更新
function handleHistoryModalVisibleUpdate(value: boolean) {
  if (!value) historyRevision++
  historyModalVisible.value = value
}

onMounted(() => {
  // 确保消息容器正确初始化并滚动到底部
  scrollToBottom()
})

async function loadSession(sessionId: string) {
  if (isLoading.value || !props.service.getSessionInfo) return
  isLoading.value = true
  const revision = historyRevision
  try {
    const { data } = await props.service.getSessionInfo(sessionId, lifetime.signal)
    if (lifetime.signal.aborted || revision !== historyRevision) return
    if (data?.session_id !== sessionId || !Array.isArray(data.messages)) {
      message.error(resolvedLabels.value.loadSessionFailed)
      return
    }
    switchSession(sessionId, data.messages)
    historyModalVisible.value = false
    await scrollToBottom()
  } catch {
    if (!lifetime.signal.aborted && revision === historyRevision)
      message.error(resolvedLabels.value.loadSessionFailed)
  } finally {
    isLoading.value = false
  }
}

function resetRequest() {
  usageInfo.value = null
  resetRetryState()
  emit('session-changed')
}
</script>

<style>
/* 聊天区域滚动条样式优化 */
.flex-1.space-y-6.overflow-y-auto {
  /* Webkit浏览器滚动条样式 */
  &::-webkit-scrollbar {
    width: 6px;
    height: 6px;
  }

  &::-webkit-scrollbar-track {
    background: #f1f1f1;
    border-radius: 10px;
  }

  &::-webkit-scrollbar-thumb {
    background: #c1c1c1;
    border-radius: 10px;
  }

  &::-webkit-scrollbar-thumb:hover {
    background: #a8a8a8;
  }

  /* Firefox浏览器滚动条样式 */
  scrollbar-width: thin;
  scrollbar-color: #c1c1c1 #f1f1f1;
}

/* 消息内容区域滚动条样式 */
.markdown-body {
  font-family:
    -apple-system,
    BlinkMacSystemFont,
    Segoe UI,
    Helvetica,
    Arial,
    sans-serif;
  font-size: 14px;
  line-height: 1.6;
  word-wrap: break-word;
  width: 100%;
  max-width: 100%;
  overflow-x: auto;
  color: #24292e;

  /* Webkit浏览器滚动条样式 */
  &::-webkit-scrollbar {
    width: 6px;
    height: 6px;
  }

  &::-webkit-scrollbar-track {
    background: #f6f8fa;
    border-radius: 10px;
  }

  &::-webkit-scrollbar-thumb {
    background: #c1c1c1;
    border-radius: 10px;
  }

  &::-webkit-scrollbar-thumb:hover {
    background: #a8a8a8;
  }

  /* Firefox浏览器滚动条样式 */
  scrollbar-width: thin;
  scrollbar-color: #c1c1c1 #f6f8fa;
}

/* 代码块滚动条样式 */
.markdown-body .code-block,
.markdown-body pre {
  /* Webkit浏览器滚动条样式 */
  &::-webkit-scrollbar {
    width: 6px;
    height: 6px;
  }

  &::-webkit-scrollbar-track {
    background: #f6f8fa;
    border-radius: 10px;
  }

  &::-webkit-scrollbar-thumb {
    background: #c1c1c1;
    border-radius: 10px;
  }

  &::-webkit-scrollbar-thumb:hover {
    background: #a8a8a8;
  }

  /* Firefox浏览器滚动条样式 */
  scrollbar-width: thin;
  scrollbar-color: #c1c1c1 #f6f8fa;
}

.markdown-body > *:first-child {
  margin-top: 0 !important;
}

.markdown-body > *:last-child {
  margin-bottom: 0 !important;
}

.markdown-body > p:first-of-type {
  position: relative;
  padding-left: 1.5em;
}

.markdown-body > p:first-of-type::before {
  content: '💡';
  position: absolute;
  left: 0;
  top: 0;
}

.markdown-body .code-block {
  margin: 0;
  padding: 16px;
  overflow: auto;
  font-size: 85%;
  line-height: 1.45;
  background-color: #f6f8fa;
  border-radius: 6px;
}

.markdown-body .hljs {
  background: transparent;
  padding: 0;
}

.markdown-body a {
  color: #0366d6;
  text-decoration: none;
}

.markdown-body a:hover {
  text-decoration: underline;
}

.markdown-body hr {
  height: 1px;
  padding: 0;
  margin: 1.5em 0;
  background-color: #e1e4e8;
  border: 0;
}

.markdown-body blockquote {
  padding: 0 1em;
  color: #6a737d;
  border-left: 0.25em solid #dfe2e5;
  margin: 0 0 16px 0;
}

.markdown-body ul,
.markdown-body ol {
  padding-left: 2em;
  margin-top: 0;
  margin-bottom: 16px;
}

.markdown-body img {
  max-width: 100%;
  box-sizing: content-box;
  background-color: #fff;
  border-radius: 3px;
}

.markdown-body pre {
  background-color: #f6f8fa;
  border-radius: 6px;
  padding: 16px;
  overflow-x: auto;
  white-space: pre-wrap;
  word-wrap: break-word;
}

.markdown-body code {
  background-color: rgba(175, 184, 193, 0.2);
  border-radius: 6px;
  padding: 0.2em 0.4em;
  font-family:
    ui-monospace,
    SFMono-Regular,
    SF Mono,
    Menlo,
    Consolas,
    Liberation Mono,
    monospace;
}

.markdown-body pre code {
  background-color: transparent;
  padding: 0;
}

.markdown-body h1,
.markdown-body h2,
.markdown-body h3,
.markdown-body h4,
.markdown-body h5,
.markdown-body h6 {
  margin-top: 24px;
  margin-bottom: 16px;
  font-weight: 600;
  line-height: 1.25;
}

.markdown-body h1 {
  font-size: 2em;
}

.markdown-body h2 {
  font-size: 1.5em;
}

.markdown-body h3 {
  font-size: 1.25em;
}

.markdown-body h4 {
  font-size: 1em;
}

.markdown-body ul,
.markdown-body ol {
  padding-left: 2em;
  margin-top: 0;
  margin-bottom: 16px;
}

.markdown-body blockquote {
  padding: 0 1em;
  color: #57606a;
  border-left: 0.25em solid #d0d7de;
  margin: 0 0 16px;
}

.markdown-body table {
  display: block;
  width: 100%;
  width: max-content;
  max-width: 100%;
  overflow: auto;
  margin-top: 0;
  margin-bottom: 16px;
  border-spacing: 0;
  border-collapse: collapse;
}

.markdown-body table th,
.markdown-body table td {
  padding: 6px 13px;
  border: 1px solid #d0d7de;
}

.markdown-body table tr {
  background-color: #ffffff;
  border-top: 1px solid #d0d7de;
}

.markdown-body table tr:nth-child(2n) {
  background-color: #f6f8fa;
}

.markdown-body img {
  max-width: 100%;
  box-sizing: content-box;
  background-color: #ffffff;
}

.markdown-body p {
  margin-top: 0;
  margin-bottom: 16px;
}
</style>
