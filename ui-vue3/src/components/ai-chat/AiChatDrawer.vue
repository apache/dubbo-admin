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
        :labels="messageLabels"
        :suggestions="suggestions"
        @retry-last-message="retryLastMessage"
        @suggestion-click="handleSuggestionClick"
      />
      <button
        v-if="activeReply"
        type="button"
        class="stop-reply"
        data-testid="stop-reply"
        @click="activeReply.abort()"
      >
        {{ resolvedLabels.stopReply }}
      </button>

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
  inject,
  ref,
  shallowReactive,
  shallowRef,
  watch,
  onMounted,
  onBeforeUnmount,
  nextTick,
  provide
} from 'vue'
import { message } from 'ant-design-vue'
import { PROVIDE_INJECT_KEY } from '@/base/enums/ProvideInject'
import { isCompleted, precedingQuestionIds, reconcileHistory, type LocalAnswer } from './transcript'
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
    isContextInvalid?: () => boolean
    matchesContext?: (context: unknown) => boolean
    streamIdleTimeoutMs?: number
    // Must return JSON-serializable data; the drawer snapshots it for retries.
    collectContext?: () => unknown
    formatError?: (error: unknown) => string | undefined
    labels?: Partial<AIChatLabels>
    suggestions?: ChatSuggestion[]
    drawerWidth?: string | number
  }>(),
  {
    open: false,
    isContextInvalid: undefined,
    streamIdleTimeoutMs: 90000,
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
  (event: 'restore-context', context?: unknown): void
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
const usingTools = ref(false)
const localAnswers = new Map<string, LocalAnswer[]>()
const checkingIdentity = inject(PROVIDE_INJECT_KEY.CHECKING_IDENTITY, ref(false))
const messageLabels = computed(() => {
  const labels = resolvedLabels.value
  if (usingTools.value) return { ...labels, thinking: labels.toolProgress }
  if (!currentSessionId.value || messages.value.length) return labels
  return { ...labels, welcomeMessage: labels.session + ' #' + currentSessionId.value.slice(-8) }
})
let nextMessageId = 0
const sessions = ref<Session[]>([])
const historyModalVisible = ref(false)
let historyLookup: AbortController | undefined

interface PendingTurn {
  text: string
  contextJSON?: string
  key: string
  accepted: boolean
  draftRevision: number
  partial: string
  completedBefore: number
  question?: ChatMessage
  userMessageId?: string
  detached?: boolean
  errorText?: string
}

const pendingTurn = shallowRef<PendingTurn>()
const lastUserMessage = computed(() => pendingTurn.value?.text ?? '')
// Cache only the draft and its unresolved turn, never other tabs' completed history.
interface ConversationDraft {
  text: string
  retry?: { turn: PendingTurn; failure: ChatMessage; context?: unknown; ownsDraft: boolean }
}
const drafts = new Map<string, ConversationDraft>()
// A remote deletion can return another draft while a new chat is already parked.
const newDrafts = shallowReactive<ConversationDraft[]>([])
const usageInfo = ref<TokenUsage | null>(null)
const lifetime = new AbortController()
const activeReply = shallowRef<AbortController>()

onBeforeUnmount(() => {
  lifetime.abort()
  activeReply.value?.abort()
  cancelHistoryLookup()
})

// 子组件引用
const messageListRef = ref<InstanceType<typeof MessageList> | null>(null)
const chatInputRef = ref<InstanceType<typeof ChatInput> | null>(null)
let draftRevision = 0
watch(
  () => chatInputRef.value?.inputMessage,
  () => {
    draftRevision++
  },
  { flush: 'sync' }
)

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
    if (!hasPendingDraft()) emit('restore-context')
  }
})

// 创建新会话
async function createNewSession(key: string) {
  try {
    const sessionId = await props.service.createSession(lifetime.signal, key)
    if (lifetime.signal.aborted) return ''
    currentSessionId.value = sessionId
    messages.value = []
    return sessionId
  } catch {
    if (!lifetime.signal.aborted) message.error(resolvedLabels.value.createSessionFailed)
    return ''
  }
}

function hasPendingDraft() {
  const turn = pendingTurn.value
  return turn && !turn.accepted && turn.text === chatInputRef.value?.inputMessage
}

function failureText(turn: PendingTurn, reason: string) {
  const match = turn.contextJSON ? JSON.parse(turn.contextJSON)?.matchContext : undefined
  const selection = [match?.projectRef, match?.taskType].filter(Boolean).join(' / ')
  if (turn.question && !turn.detached && !selection) return reason
  return [
    reason,
    resolvedLabels.value.retryTarget,
    turn.text,
    selection || resolvedLabels.value.noRetryContext
  ].join('\n')
}

function preserveReadingPosition() {
  const restore = messageListRef.value?.captureReadingPosition?.()
  if (restore) void nextTick(restore)
}

function mergeHistory(id: string, history: ChatMessage[], current = true) {
  const { messages: rows, remaining } = reconcileHistory(
    history,
    current ? messages.value : [],
    localAnswers.get(id) ?? []
  )
  if (remaining.length) localAnswers.set(id, remaining)
  else localAnswers.delete(id)
  return rows
}

function captureDraft(syncing: boolean): ConversationDraft {
  const draft: ConversationDraft = { text: chatInputRef.value?.inputMessage ?? '' }
  const turn = pendingTurn.value
  const failure = messages.value[messages.value.length - 1]
  if (turn && failure?.type === 'error') {
    draft.retry = { turn, failure, ownsDraft: turn.draftRevision === draftRevision }
    if (!syncing && hasPendingDraft()) {
      draft.retry.context =
        props.isContextInvalid?.() && turn.contextJSON
          ? JSON.parse(turn.contextJSON)
          : props.collectContext?.()
    }
  }
  return draft
}

function exchangeDraft(sessionId: string, syncing: boolean) {
  const current = currentSessionId.value
  const leaving = captureDraft(syncing)
  if (current && current === sessionId) return leaving

  const entering = sessionId ? drafts.get(sessionId) : newDrafts.shift()
  if (sessionId) drafts.delete(sessionId)
  if (leaving.text || leaving.retry) {
    if (current) drafts.set(current, leaving)
    // Visiting history parks the active draft first. Switching between
    // unsent chats rotates them so neither has to be sent to see the other.
    else if (sessionId) newDrafts.unshift(leaving)
    else newDrafts.push(leaving)
  }
  return entering
}

function switchSession(sessionId: string, transcript: ChatMessage[], syncing = false) {
  const sameSession = sessionId === currentSessionId.value
  const draft = exchangeDraft(sessionId, syncing)
  if (!syncing && chatInputRef.value) chatInputRef.value.inputMessage = draft?.text ?? ''
  const saved = draft?.retry
  const result = mergeHistory(sessionId, transcript, sameSession)
  currentSessionId.value = sessionId
  messages.value = result
  if (sameSession) preserveReadingPosition()
  pendingTurn.value = undefined
  if (saved && !isCompleted(transcript, saved.turn.userMessageId)) {
    const { turn, failure } = saved
    if (saved.ownsDraft) turn.draftRevision = draftRevision
    // A lost response before headers has no reliable ID. The error names
    // its own question until replay tells us which pair was committed.
    turn.detached = !turn.userMessageId && transcript.length > turn.completedBefore
    if (!turn.detached && turn.question) messages.value.push(turn.question)
    messages.value.push({
      ...failure,
      content: failureText(turn, turn.errorText ?? failure.content)
    })
    pendingTurn.value = turn
  }
  if (syncing) return
  usageInfo.value = null
  emit('restore-context', saved?.context)
  emit('session-changed')
}

function forgetSession(recovered = '') {
  pendingTurn.value = undefined
  if (chatInputRef.value) chatInputRef.value.inputMessage = ''
  if (recovered) newDrafts.unshift({ text: recovered })
  switchSession('', [])
}

function inaccessibleStatus(error: unknown) {
  const err = error as
    | { code?: string; status?: number; response?: { status?: number; data?: { code?: string } } }
    | undefined
  if ((err?.response?.data?.code ?? err?.code) !== 'RESOURCE_NOT_ACCESSIBLE') return
  const status = err?.response?.status ?? err?.status
  if (status === 400 || status === 404) return status
}

function retireSession(id: string, external: boolean, fallback = '') {
  sessions.value = sessions.value.filter((row) => row.session_id !== id)
  drafts.delete(id)
  localAnswers.delete(id)
  if (currentSessionId.value !== id) return
  const draft = chatInputRef.value?.inputMessage || fallback
  forgetSession(external ? draft : '')
  if (external) {
    message.warning(
      newDrafts.length ? resolvedLabels.value.anotherDraft : resolvedLabels.value.unavailableSession
    )
  }
}

async function deleteSession(sessionId: string, clearing = false) {
  if (isLoading.value || lifetime.signal.aborted || !props.service.deleteSession) return
  isLoading.value = true
  try {
    await props.service.deleteSession(sessionId, lifetime.signal)
    if (lifetime.signal.aborted) return
    retireSession(sessionId, false)
    announceChange()
    message.success(
      clearing ? resolvedLabels.value.historyCleared : resolvedLabels.value.sessionDeleted
    )
  } catch (error) {
    if (lifetime.signal.aborted) return
    // An acknowledged delete may have lost its response. Keep the draft
    // unless the service confirms that this session is no longer available.
    let gone = inaccessibleStatus(error)
    if (!gone && props.service.getSessionInfo) {
      try {
        await props.service.getSessionInfo(sessionId, lifetime.signal)
      } catch (check) {
        gone = inaccessibleStatus(check)
      }
    }
    if (lifetime.signal.aborted) return
    if (gone) {
      retireSession(sessionId, false)
      announceChange()
      message.success(resolvedLabels.value.sessionDeleted)
    } else message.error(resolvedLabels.value.deleteSessionFailed)
  } finally {
    isLoading.value = false
  }
}

function retryLastMessage() {
  if (!pendingTurn.value) {
    message.warning(resolvedLabels.value.noRetryMessage)
    return
  }
  // Explicit retries keep the original context even if the composer changed.
  return sendMessage(pendingTurn.value)
}

function visiblePairCount() {
  return messages.value.filter(
    (row) => row.role === 'assistant' && (!row.type || row.type === 'normal')
  ).length
}

function prepareTurn(text: string): PendingTurn {
  const contextJSON = JSON.stringify(props.collectContext?.())
  const previous = pendingTurn.value
  // A missing response does not mean that the server did not execute the
  // request. The draft retained before headers is another way to retry it.
  if (
    previous &&
    !previous.accepted &&
    previous.text === text &&
    previous.contextJSON === contextJSON
  ) {
    return previous
  }
  // An answer retained after a failed write may never reach server history.
  const localPairs =
    localAnswers.get(currentSessionId.value)?.filter(({ answer }) => answer.type !== 'error')
      .length ?? 0
  return {
    text,
    contextJSON,
    key: generateIdempotencyKey(),
    accepted: false,
    draftRevision,
    partial: '',
    completedBefore: (visiblePairCount() - localPairs) * 2
  }
}

async function refreshAfterReplay(turn: PendingTurn, signal: AbortSignal) {
  const { getSessionInfo } = props.service
  const sessionId = currentSessionId.value
  if (!getSessionInfo || !sessionId || signal.aborted) return
  try {
    const { data } = await getSessionInfo(sessionId, signal)
    if (signal.aborted || currentSessionId.value !== sessionId) return
    if (
      data.session_id === sessionId &&
      Array.isArray(data.messages) &&
      (turn.userMessageId
        ? isCompleted(data.messages, turn.userMessageId)
        : data.messages.length >= turn.completedBefore + 2)
    ) {
      messages.value = mergeHistory(sessionId, data.messages)
      preserveReadingPosition()
    }
  } catch {
    // Replaying succeeded. A separate history read failure must not turn
    // that success into another retry or discard the answer.
    if (!signal.aborted) message.warning(resolvedLabels.value.loadSessionFailed)
  }
}

// Keep streaming presentation independent from draft ownership and replay.
async function consumeReply(
  stream: ReadableStream<Uint8Array>,
  signal: AbortSignal,
  aiMessage: ChatMessage,
  showPartial: boolean,
  resetWatchdog: () => void
): Promise<boolean> {
  let persisted = true
  for await (const event of readChatEvents(stream, signal)) {
    signal.throwIfAborted()
    resetWatchdog()
    switch (event.type) {
      case 'tool_progress':
        usingTools.value = true
        break
      case 'content_block_start':
        if (aiMessage.content) aiMessage.content += '\n\n'
        break
      case 'content_block_delta':
        if (event.delta?.type !== 'text_delta' || typeof event.delta.text !== 'string') break
        usingTools.value = false
        aiMessage.content += event.delta.text
        if (showPartial) {
          messages.value[messages.value.length - 1] = { ...aiMessage }
          throttledScrollToBottom()
        }
        break
      case 'message_delta':
        usageInfo.value = event.usage ?? event.final?.usage ?? usageInfo.value
        if (event.final?.degradation_reason === 'PERSISTENCE_UNAVAILABLE') {
          persisted = false
          message.warning(resolvedLabels.value.persistenceDegraded)
        }
        break
      case 'error':
        throw new Error(
          event.error?.message || event.message || resolvedLabels.value.unknownStreamError
        )
    }
  }
  signal.throwIfAborted()
  if (!aiMessage.content.trim()) throw new InvalidChatStream()
  return persisted
}

function replyFailure(error: unknown, aborted: boolean, timedOut: boolean): string {
  const labels = resolvedLabels.value
  if (aborted) return timedOut ? labels.replyTimedOut : labels.replyStopped
  if (error instanceof InvalidChatStream) return labels.parseStreamError
  const formatted = props.formatError?.(error)
  if (formatted) return formatted
  const cause = error as {
    message?: unknown
    response?: { data?: { message?: unknown; error?: unknown } }
  } | null
  const data = cause?.response?.data
  if (data) {
    const detail = data.message || data.error
    return typeof detail === 'string' && detail ? detail : labels.requestFailed
  }
  const detail = cause?.message
  if (typeof detail !== 'string' || !detail) return labels.requestFailed
  if (detail.includes('Failed to fetch') || detail.includes('NetworkError'))
    return labels.networkError
  return detail.includes('HTTP error') ? labels.serverError : detail
}

function retainAnswer(turn: PendingTurn, answer: ChatMessage) {
  if (!turn.question || turn.detached) return
  const id = currentSessionId.value
  const retained = localAnswers.get(id) ?? []
  retained.push({
    question: turn.question,
    answer,
    position: turn.completedBefore,
    precedingIds: precedingQuestionIds(messages.value.slice(0, -2))
  })
  localAnswers.set(id, retained)
}

async function sendMessage(replay?: PendingTurn) {
  const inputMsg = replay?.text ?? chatInputRef.value?.inputMessage ?? ''
  if (!inputMsg.trim() || isLoading.value || lifetime.signal.aborted) return

  // An options request can clear an unavailable selector. This isn't a
  // deliberate choice to start a second turn with no matching criteria.
  if (!replay && props.isContextInvalid?.() && hasPendingDraft()) {
    message.warning(resolvedLabels.value.retrySelection)
    return
  }

  let turn: PendingTurn
  let context: unknown
  try {
    turn = replay ?? prepareTurn(inputMsg)
    context = turn.contextJSON === undefined ? undefined : JSON.parse(turn.contextJSON)
  } catch {
    pendingTurn.value = undefined
    addErrorMessage(resolvedLabels.value.requestFailed)
    return
  }

  // Each pending turn has at most one trailing error. Reuse its user node.
  const retry = turn === pendingTurn.value
  if (retry) messages.value.pop()
  else if (pendingTurn.value?.partial) {
    // A new question retires the retry action, not the text already received.
    retainAnswer(pendingTurn.value, messages.value[messages.value.length - 1])
  }
  pendingTurn.value = turn
  isLoading.value = true
  if (!currentSessionId.value) {
    const sessionId = await createNewSession(turn.key)
    if (lifetime.signal.aborted) return
    if (!sessionId) {
      turn.errorText = resolvedLabels.value.createSessionUnavailable
      addErrorMessage(failureText(turn, turn.errorText))
      isLoading.value = false
      return
    }
  }

  if (!turn.question) {
    turn.question = {
      id: 'local-' + ++nextMessageId,
      content: inputMsg,
      role: 'user',
      timestamp: Date.now()
    }
    messages.value.push(turn.question)
  }

  const aiMessage: ChatMessage = {
    id: 'local-' + ++nextMessageId,
    content: '',
    role: 'assistant',
    timestamp: Date.now() + 1
  }

  // Keep the last incomplete answer visible until its replay completes.
  messages.value.push(
    turn.partial ? { ...aiMessage, type: 'error', content: turn.partial } : aiMessage
  )
  isAiThinking.value = true // 立即设置AI思考状态

  // 清空之前的使用情况信息
  usageInfo.value = null

  // 发送消息后滚动到底部
  await scrollToBottom()

  if (lifetime.signal.aborted) return
  // Only silence times out. A long reply can keep streaming indefinitely.
  const reply = new AbortController()
  activeReply.value = reply
  let idleTimer: ReturnType<typeof setTimeout> | undefined
  let timedOut = false
  let persisted: boolean
  function resetWatchdog() {
    clearTimeout(idleTimer)
    idleTimer = setTimeout(() => {
      timedOut = true
      reply.abort()
    }, props.streamIdleTimeoutMs)
  }
  resetWatchdog()
  try {
    // 发送消息并获取流式响应
    const response = await props.service.sendChatMessage(
      inputMsg,
      currentSessionId.value,
      context,
      turn.key,
      reply.signal
    )
    const stream = 'stream' in response ? response.stream : response
    if (reply.signal.aborted) {
      void stream.cancel().catch(() => {})
      reply.signal.throwIfAborted()
    }
    resetWatchdog()
    if ('userMessageId' in response) {
      turn.userMessageId = response.userMessageId
      // A gateway can lose the preceding response before we receive its ID.
      if (response.completedTurns !== undefined) turn.completedBefore = response.completedTurns * 2
    }
    const alreadySaved = retry && isCompleted(messages.value, turn.userMessageId)
    if (alreadySaved && messages.value[messages.value.length - 2]?.id === turn.question.id) {
      // A replay can identify an optimistic question even if the follow-up GET fails.
      messages.value.splice(-2, 1)
      turn.detached = true
    }
    if (turn.userMessageId && !alreadySaved) turn.question.serverId = turn.userMessageId
    if (turn.detached && !alreadySaved) {
      // Another tab may have written a different question while ours was
      // offline. Keep this pair together even if the next history read fails.
      messages.value.splice(-1, 0, turn.question)
      turn.detached = false
    }
    // A replay must not consume a newly typed draft, even when the text
    // matches. A rejected request still owns its untouched draft.
    const ownsDraft =
      !turn.accepted &&
      (!replay || turn.draftRevision === draftRevision) &&
      chatInputRef.value?.inputMessage === inputMsg &&
      (!replay || !props.matchesContext || props.matchesContext(context))
    turn.accepted = true
    if (ownsDraft && chatInputRef.value) {
      chatInputRef.value.inputMessage = ''
      emit('request-accepted', context)
    }

    persisted = await consumeReply(
      stream,
      reply.signal,
      aiMessage,
      !turn.partial && !alreadySaved,
      resetWatchdog
    )
    if (alreadySaved) {
      // The committed pair is already in the right place. Drop only our placeholder.
      messages.value.pop()
      preserveReadingPosition()
    } else if (turn.partial) {
      messages.value[messages.value.length - 1] = aiMessage
      throttledScrollToBottom()
    }
    if (!persisted && !alreadySaved) retainAnswer(turn, aiMessage)
    pendingTurn.value = undefined
    announceChange()
  } catch (error) {
    if (lifetime.signal.aborted) return
    // Chat validates the selected project (404) before the session (400).
    const status = reply.signal.aborted ? undefined : inaccessibleStatus(error)
    if (status === 400) {
      retireSession(currentSessionId.value, true, inputMsg)
      return
    }
    const errorMessage =
      status === 404
        ? resolvedLabels.value.retrySelection
        : replyFailure(error, reply.signal.aborted, timedOut)

    // A replay can omit tool progress and start with the actual answer.
    // Prefer that version, but never shorten a matching prefix or splice two
    // different versions together. Keep the row ID so scroll position survives.
    if (aiMessage.content.trim() && !turn.partial.startsWith(aiMessage.content)) {
      turn.partial = aiMessage.content
    }
    turn.errorText = turn.partial ? errorMessage + '\n\n' + turn.partial : errorMessage
    messages.value[messages.value.length - 1] = {
      ...aiMessage,
      type: 'error',
      content: failureText(turn, turn.errorText)
    }
    return
  } finally {
    usingTools.value = false
    clearTimeout(idleTimer)
    activeReply.value = undefined
    isLoading.value = false
    isAiThinking.value = false
  }

  // Release the send first. Closing the drawer can then cancel just the read.
  if (retry && persisted && localDrawerOpen.value) {
    await readHistory((signal) => refreshAfterReplay(turn, signal))
  }
}

// An existing session can have zero completed messages. Its draft is
// distinct from the unsent draft in a brand new chat.
provide(
  'aiChatNewChatDisabled',
  computed(
    () =>
      isLoading.value || (!currentSessionId.value && !messages.value.length && !newDrafts.length)
  )
)

provide(
  'aiChatDeleteDialog',
  computed(() =>
    Boolean(props.service.deleteSession && (currentSessionId.value || historyModalVisible.value))
  )
)

const removal = ref<{ id: string; clearing: boolean; preview: string }>()

// Until the confirmation has taken focus, Escape would otherwise close
// the underlying history dialog and leave its destructive action active.
watch(
  removal,
  (target, _, onCleanup) => {
    if (!target) return
    const dismiss = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.isComposing) return
      event.preventDefault()
      event.stopPropagation()
      if (!isLoading.value) removal.value = undefined
    }
    document.addEventListener('keydown', dismiss, true)
    onCleanup(() => document.removeEventListener('keydown', dismiss, true))
  },
  { flush: 'sync' }
)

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

function cancelHistoryLookup() {
  if (!historyLookup) return
  historyLookup.abort()
  historyLookup = undefined
  isLoading.value = false
}

// Closing a dialog cancels only a read. A send or deletion may already have
// reached the server and owns its own loading state until it finishes.
async function readHistory(read: (signal: AbortSignal) => Promise<void>) {
  if (isLoading.value || lifetime.signal.aborted) return
  const lookup = new AbortController()
  historyLookup = lookup
  isLoading.value = true
  try {
    await read(lookup.signal)
  } catch {
    if (!lookup.signal.aborted) message.error(resolvedLabels.value.loadSessionFailed)
  } finally {
    if (historyLookup === lookup) {
      historyLookup = undefined
      isLoading.value = false
    }
  }
}

// Signal only that history may have changed. Session identifiers, messages
// and draft context never pass between tabs. Verify the server's view.
const historyHint = 'dubbo-admin:chat-change'
const refreshTarget = shallowRef<{ id: string }>()
function scheduleRefresh() {
  const id = currentSessionId.value
  if (id && props.service.getSessionInfo) refreshTarget.value = { id }
}
function announceChange() {
  if (!props.service.getSessionInfo) return
  try {
    localStorage.setItem(historyHint, 'refresh')
    localStorage.removeItem(historyHint)
  } catch {
    // Returning to the tab also triggers reconciliation after verification.
  }
}
function changedElsewhere(event: StorageEvent) {
  if (event.key === historyHint && event.newValue === 'refresh') scheduleRefresh()
}
onMounted(() => window.addEventListener('storage', changedElsewhere))
onBeforeUnmount(() => window.removeEventListener('storage', changedElsewhere))

watch(checkingIdentity, (checking) => {
  if (!checking && !refreshTarget.value) scheduleRefresh()
})

// Never disable the composer for a background read. Invalidate its result
// when a foreground action starts, then refresh the same session once idle.
watch(
  [
    refreshTarget,
    currentSessionId,
    checkingIdentity,
    isLoading,
    localDrawerOpen,
    historyModalVisible,
    removal
  ],
  async ([target, id, checking, busy, open, historyOpen, deleting], _, onCleanup) => {
    if (!target) return
    if (target.id !== id) {
      refreshTarget.value = undefined
      return
    }
    const get = props.service.getSessionInfo
    if (!get || checking || busy || !open || historyOpen || deleting) return
    const lookup = new AbortController()
    const { signal } = lookup
    onCleanup(() => lookup.abort())
    try {
      const { data } = await get(id, signal)
      if (!signal.aborted && data.session_id === id && Array.isArray(data.messages)) {
        switchSession(id, data.messages, true)
      }
    } catch (error) {
      if (signal.aborted) return
      if (inaccessibleStatus(error)) retireSession(id, true)
      else message.error(resolvedLabels.value.loadSessionFailed)
    } finally {
      if (!signal.aborted) refreshTarget.value = undefined
    }
  },
  { flush: 'sync' }
)

function handleViewHistory() {
  const { getSessions } = props.service
  if (!supportsHistory.value || !getSessions) return
  return readHistory(async (signal) => {
    const list = await getSessions(signal)
    if (signal.aborted) return
    sessions.value = list
      .filter((session) => session?.session_id)
      .sort(
        (a, b) =>
          Date.parse(b.updated_at || b.created_at) - Date.parse(a.updated_at || a.created_at)
      )
    historyModalVisible.value = true
  })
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
  if (!value) cancelHistoryLookup()
  historyModalVisible.value = value
}

onMounted(() => {
  // 确保消息容器正确初始化并滚动到底部
  scrollToBottom()
})

function loadSession(sessionId: string) {
  const { getSessionInfo } = props.service
  if (!getSessionInfo) return
  return readHistory(async (signal) => {
    const { data } = await getSessionInfo(sessionId, signal)
    if (signal.aborted) return
    if (data?.session_id !== sessionId || !Array.isArray(data.messages)) {
      message.error(resolvedLabels.value.loadSessionFailed)
      return
    }
    switchSession(sessionId, data.messages)
    historyModalVisible.value = false
    await scrollToBottom()
  })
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

<style scoped>
.stop-reply {
  align-self: center;
  flex-shrink: 0;
  padding: 4px 12px;
  border-radius: 8px;
  color: #246759;
  background: #e5f6ef;
  cursor: pointer;
}
</style>
