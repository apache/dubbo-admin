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
    :aria-label="resolvedLabels.title"
    placement="right"
    :closable="false"
    :width="typeof drawerWidth === 'number' ? 'min(100vw, ' + drawerWidth + 'px)' : drawerWidth"
    :body-style="{ padding: 0, overflow: 'hidden' }"
  >
    <section class="chat-shell">
      <header class="chat-header">
        <h2><ChatMark />{{ resolvedLabels.title }}</h2>
        <button
          v-if="supportsHistory"
          type="button"
          class="history"
          data-testid="chat-history"
          :title="resolvedLabels.history"
          :aria-label="resolvedLabels.history"
          :disabled="isLoading"
          @click="handleViewHistory"
        >
          <HistoryOutlined /><span class="action-text">{{ resolvedLabels.history }}</span>
        </button>
        <button
          type="button"
          class="new-chat"
          data-testid="new-chat"
          :disabled="!messages.length || isLoading"
          :title="resolvedLabels.newChat"
          :aria-label="resolvedLabels.newChat"
          @click="handleNewChat"
        >
          <PlusOutlined /><span class="action-text">{{ resolvedLabels.newChat }}</span>
        </button>
        <span class="divider" aria-hidden="true" />
        <DeleteButton
          v-if="messages.length"
          icon-only
          data-testid="clear-chat"
          :label="resolvedLabels.clearHistory"
          :disabled="isLoading"
          @click="clearHistory"
        />
        <button
          type="button"
          class="close"
          :aria-label="resolvedLabels.close"
          :title="resolvedLabels.close"
          @click="localDrawerOpen = false"
        >
          <CloseOutlined />
        </button>
      </header>
      <MessageList
        ref="messageListRef"
        :messages="messages"
        :is-ai-thinking="isAiThinking"
        :is-loading="isLoading"
        :last-user-message="lastUserMessage"
        :md="md"
        :labels="resolvedLabels"
        :suggestions="suggestions"
        :follow-ups="followUps"
        :draft="chatInputRef?.inputMessage"
        @retry-last-message="retryLastMessage"
        @suggestion-click="handleSuggestionClick"
      />
      <footer class="chat-footer">
        <ChatInput
          ref="chatInputRef"
          :is-loading="isLoading"
          :labels="resolvedLabels"
          @send-message="sendMessage"
          @keydown="handleKeyDown"
        >
          <slot name="context" />
        </ChatInput>
        <div class="composer-hint" :class="{ 'has-usage': usageInfo }">
          <span>{{ resolvedLabels.shortcut }}</span>
          <details
            v-if="usageInfo"
            class="usage"
            ref="usagePanel"
            @toggle="usageOpen = !!usagePanel?.open"
            @keydown.esc="closeUsage"
          >
            <summary :title="resolvedLabels.usage">
              <PieChartOutlined />
              {{ resolvedLabels.totalTokens }} {{ (usageInfo.totalTokens ?? 0).toLocaleString() }}
              <DownOutlined class="caret" />
            </summary>
            <div class="usage-panel">
              <strong>{{ resolvedLabels.usage }}</strong>
              <span
                >{{ resolvedLabels.inputTokens }}
                <b>{{ (usageInfo.inputTokens ?? 0).toLocaleString() }}</b></span
              >
              <span
                >{{ resolvedLabels.outputTokens }}
                <b>{{ (usageInfo.outputTokens ?? 0).toLocaleString() }}</b></span
              >
            </div>
          </details>
        </div>
      </footer>
    </section>
  </a-drawer>
  <SessionHistoryModal
    v-if="supportsHistory"
    :visible="historyModalVisible"
    :sessions="sessions"
    :labels="resolvedLabels"
    @update:visible="handleHistoryModalVisibleUpdate"
    @load-session="loadSession"
    @delete-session="deleteSession"
  />
</template>

<script setup lang="ts">
import { computed, ref, shallowRef, watch, onMounted, nextTick } from 'vue'
import { message } from 'ant-design-vue'
import MarkdownIt from 'markdown-it'
import hljs from 'highlight.js'
import 'highlight.js/styles/github.css' // 使用 GitHub 风格的代码高亮主题
import MessageList from './MessageList.vue'
import ChatInput from './ChatInput.vue'
import SessionHistoryModal from './SessionHistoryModal.vue'
import ChatMark from './ChatMark.vue'
import DeleteButton from './DeleteButton.vue'
import {
  CloseOutlined,
  HistoryOutlined,
  PlusOutlined,
  DownOutlined,
  PieChartOutlined
} from '@ant-design/icons-vue'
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
    followUps?: ChatSuggestion[]
    drawerWidth?: string | number
  }>(),
  {
    open: false,
    collectContext: undefined,
    formatError: undefined,
    labels: () => ({}),
    suggestions: () => [],
    followUps: () => [],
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
const sessions = ref<Session[]>([])
const historyModalVisible = ref(false)

const lastUserMessage = ref<string>('') // 保存最后一次用户消息用于重试
const lastRequestContext = shallowRef<unknown>()
const lastIdempotencyKey = ref('')
const usageInfo = ref<any>(null) // 保存使用情况信息

// Clear retry state whenever the active conversation changes. Otherwise a stale
// message, context snapshot, or idempotency key could be replayed into a
// different Session.
function resetRetryState() {
  lastUserMessage.value = ''
  lastRequestContext.value = undefined
  lastIdempotencyKey.value = ''
}

// 子组件引用
const messageListRef = ref<InstanceType<typeof MessageList> | null>(null)
const chatInputRef = ref<InstanceType<typeof ChatInput> | null>(null)

// 节流滚动函数，避免频繁滚动影响性能
let scrollTimeout: any | null = null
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
    id: Date.now().toString(),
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
  }
})

// 创建新会话
async function createNewSession() {
  try {
    const sessionId = await props.service.createSession()
    currentSessionId.value = sessionId
    messages.value = []
    return sessionId
  } catch (error) {
    message.error(resolvedLabels.value.createSessionFailed)
    console.error(resolvedLabels.value.createSessionFailed, error)
    return ''
  }
}

// 获取会话列表
async function fetchSessions() {
  if (!props.service.getSessions) return
  try {
    sessions.value = await props.service.getSessions()
  } catch (error) {
    console.error('获取会话列表失败:', error)
  }
}

// 获取特定会话信息
async function fetchSessionInfo(sessionId: string) {
  if (!props.service.getSessionInfo) return null
  try {
    const response = await props.service.getSessionInfo(sessionId)
    return response.data
  } catch (error) {
    console.error('获取会话信息失败:', error)
    return null
  }
}

// 删除会话
async function deleteSession(sessionId: string) {
  if (isLoading.value) return
  if (!props.service.deleteSession) return
  try {
    await props.service.deleteSession(sessionId)
    if (currentSessionId.value === sessionId) {
      currentSessionId.value = ''
      messages.value = []
      resetRequest()
    }
    await fetchSessions()
    message.success(resolvedLabels.value.sessionDeleted)
  } catch (error) {
    message.error(resolvedLabels.value.deleteSessionFailed)
    console.error(resolvedLabels.value.deleteSessionFailed, error)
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
  lastUserMessage.value = inputMsg
  lastRequestContext.value = context
  lastIdempotencyKey.value = idempotencyKey
  isLoading.value = true

  // 如果没有当前会话ID，先创建一个新会话
  if (!currentSessionId.value) {
    const sessionId = await createNewSession()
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
      id: Date.now().toString(),
      content: inputMsg,
      role: 'user',
      timestamp: Date.now()
    }
    userMessage.content = inputMsg
    if (!existing) messages.value.push(userMessage)
  } else {
    userMessage = {
      id: Date.now().toString(),
      content: inputMsg,
      role: 'user',
      timestamp: Date.now()
    }
    messages.value.push(userMessage)
  }

  const aiMessage: ChatMessage = {
    id: (Date.now() + 1).toString(),
    content: '',
    role: 'assistant',
    timestamp: Date.now() + 1
  }

  messages.value.push(aiMessage)
  isLoading.value = true
  isAiThinking.value = true // 立即设置AI思考状态

  // 清空之前的使用情况信息
  usageInfo.value = null

  // 发送消息后滚动到底部
  await scrollToBottom()

  try {
    // 发送消息并获取流式响应
    const stream = await props.service.sendChatMessage(
      userMessage.content,
      currentSessionId.value,
      context,
      idempotencyKey
    )
    emit('request-accepted', context)
    // Clear only after the request is accepted; rejected sends keep the draft.
    if (!isRetry && chatInputRef.value) {
      chatInputRef.value.inputMessage = ''
    }

    // 处理SSE流
    const reader = stream.getReader()
    if (!reader) throw new Error('无法读取响应流')

    const decoder = new TextDecoder()
    let partialChunk = ''
    let hasError = false

    // eslint-disable-next-line no-constant-condition
    while (true) {
      const { done, value } = await reader.read()
      if (done) break

      // 解码并处理数据
      const chunk = decoder.decode(value, { stream: true })
      partialChunk += chunk

      // 处理可能的多行数据
      let lines = partialChunk.split('\n')

      // 如果最后一行不完整，保存到partialChunk中
      if (!chunk.endsWith('\n')) {
        partialChunk = lines.pop() || ''
      } else {
        partialChunk = ''
      }

      // 处理每一对事件和数据
      for (let i = 0; i < lines.length - 1; i++) {
        const line = lines[i]
        const nextLine = lines[i + 1]

        if (line.trim() === '') continue
        console.log('[ line ] >', line)

        // 解析事件类型和数据
        if (line.startsWith('event: ')) {
          const eventType = line.substring(7).trim()
          console.log('[ eventType ] >', eventType)

          // 确保下一行是数据行
          if (!nextLine || !nextLine.startsWith('data: ')) continue

          // 跳过已处理的数据行
          i++

          const dataStr = nextLine.substring(6)

          // 跳过空数据行
          if (!dataStr.trim()) continue

          try {
            const data = JSON.parse(dataStr)

            // 根据事件类型处理数据
            switch (eventType) {
              case 'message_start':
                console.log('开始新的消息')
                aiMessage.content = ''
                // isAiThinking.value = true // 已在函数开始时设置
                break

              case 'content_block_start':
                console.log('开始新的内容块', data.index)
                // 如果是新的内容块且已有内容，添加适当的间距
                if (aiMessage.content && data.index > 0) {
                  aiMessage.content += '\n\n'
                }
                break

              case 'content_block_delta':
                if (data.delta?.type === 'text_delta' && data.delta?.text) {
                  const textContent = data.delta.text
                  console.log('内容块 delta', data.index, textContent)
                  // 过滤掉可能包含的元数据或token信息
                  const isMetadata =
                    textContent.includes('"inputCharacters"') ||
                    textContent.includes('"outputTokens"') ||
                    textContent.includes('"usage"') ||
                    textContent.includes('"totalTokens"') ||
                    textContent.includes('"evidence"') ||
                    textContent.includes('"final_answer"') ||
                    textContent.includes('"summary"') ||
                    textContent.includes('"heartbeat"') ||
                    textContent.includes('"stop_reason"') ||
                    textContent.includes('"inputTokens"') ||
                    textContent.includes('"outputCharacters"')

                  if (!isMetadata) {
                    // 将新文本添加到消息内容中
                    aiMessage.content += textContent
                    // 直接更新最后一条消息，避免创建新数组
                    const lastIndex = messages.value.length - 1
                    if (lastIndex >= 0) {
                      messages.value[lastIndex] = { ...aiMessage }
                    }
                    // 实时滚动到底部（节流）
                    throttledScrollToBottom()
                  }
                }
                break

              case 'content_block_stop': {
                console.log('内容块结束')
                // 在内容块结束时添加水平分隔线
                if (aiMessage.content.trim()) {
                  aiMessage.content += '\n\n---\n\n'
                }
                // 创建新的消息数组以触发响应式更新
                const updatedBlockMessages = [...messages.value]
                // 更新最后一条消息
                updatedBlockMessages[updatedBlockMessages.length - 1] = { ...aiMessage }
                // 更新消息列表
                messages.value = updatedBlockMessages
                break
              }

              case 'message_delta':
                // 处理消息更新，比如处理建议的动作等
                if (data.delta?.suggested_actions) {
                  console.log('收到建议动作:', data.delta.suggested_actions)
                }
                console.log('lg', data)

                // 如果包含final字段，说明是最终的元数据，不需要显示
                if (data.final) {
                  console.log('收到最终元数据:', data.final)
                  // 保存使用情况信息
                  if (data.final.usage) {
                    usageInfo.value = data.final.usage
                  }
                  if (data.final.degradation_reason === 'PERSISTENCE_UNAVAILABLE') {
                    message.warning(resolvedLabels.value.persistenceDegraded)
                  }
                  // 不处理final数据，避免显示在聊天界面
                }
                break

              case 'message_stop':
                console.log('消息结束')
                // 标记AI不再思考
                isAiThinking.value = false
                break

              case 'error':
                hasError = true
                isAiThinking.value = false
                console.error('SSE 流错误:', data)

                // 如果已经有内容，保留内容并添加单独的错误消息
                if (aiMessage.content.trim()) {
                  // 更新最后一条AI消息，保持原有内容
                  const lastIndex = messages.value.length - 1
                  if (lastIndex >= 0) {
                    messages.value[lastIndex] = { ...aiMessage }
                  }

                  // 添加单独的错误消息气泡
                  const errorMsg =
                    data.error?.message || data.message || resolvedLabels.value.unknownStreamError
                  addErrorMessage(errorMsg)
                } else {
                  // 如果没有内容，移除AI消息并添加纯错误消息
                  messages.value.pop()
                  const errorMsg =
                    data.error?.message || data.message || resolvedLabels.value.unknownStreamError
                  addErrorMessage(errorMsg)
                }
                break

              default:
                console.log(`收到事件: ${eventType}`, data)
            }
          } catch (e) {
            console.error(`解析 ${eventType} 事件数据失败:`, e, dataStr)
            // 如果解析失败，检查是否是错误事件
            if (eventType === 'error') {
              hasError = true
              isAiThinking.value = false
              messages.value.pop()
              addErrorMessage(resolvedLabels.value.parseStreamError)
            }
          }
        }
      }
    }

    // 如果处理过程中出现错误，添加错误提示
    if (hasError && !aiMessage.content) {
      aiMessage.content = resolvedLabels.value.processingError
    }
  } catch (error: any) {
    console.error('发送消息失败:', error)

    // 处理错误响应
    const formattedError = props.formatError?.(error)
    let errorMessage = formattedError || resolvedLabels.value.requestFailed
    if (!formattedError && error.response?.data) {
      // JSON 格式的错误响应，直接使用 message 字段
      errorMessage = error.response.data.message || error.response.data.error || errorMessage
    } else if (!formattedError && error.message) {
      // 普通的 Error 对象
      if (error.message.includes('Failed to fetch') || error.message.includes('NetworkError')) {
        errorMessage = resolvedLabels.value.networkError
      } else if (error.message.includes('HTTP error')) {
        errorMessage = resolvedLabels.value.serverError
      } else {
        errorMessage = error.message
      }
    }

    // 检查是否有部分内容需要保留
    if (aiMessage.content.trim()) {
      // 如果有内容，保留AI消息并添加单独的错误消息
      const lastIndex = messages.value.length - 1
      if (lastIndex >= 0) {
        messages.value[lastIndex] = { ...aiMessage }
      }
      // 添加单独的错误消息气泡
      addErrorMessage(errorMessage)
    } else {
      // 如果没有内容，移除AI消息并添加纯错误消息
      messages.value.pop()
      addErrorMessage(errorMessage)
    }
  } finally {
    isLoading.value = false
    isAiThinking.value = false
  }
}

// 清空历史消息
function clearHistory() {
  messages.value = []
  usageInfo.value = null
  resetRetryState()
  message.success(resolvedLabels.value.historyCleared)
}

// 处理新对话按钮点击
async function handleNewChat() {
  if (isLoading.value) return
  isLoading.value = true
  try {
    // 创建新对话
    const session = await createNewSession()
    if (!session) return
    resetRequest()
    // 清空使用情况信息
    usageInfo.value = null
    message.success(resolvedLabels.value.newChatCreated)
  } finally {
    isLoading.value = false
  }
}

// 处理对话历史按钮点击
async function handleViewHistory() {
  if (!supportsHistory.value) return
  await fetchSessions()
  historyModalVisible.value = true
}

// 处理键盘事件
function handleKeyDown(event: KeyboardEvent) {
  if (event.key === 'Enter' && !event.shiftKey) {
    event.preventDefault()
    sendMessage()
  }
}

const usagePanel = ref<HTMLDetailsElement>()
const usageOpen = ref(false)
watch([usagePanel, usageOpen], ([panel, open], _, onCleanup) => {
  if (!panel || !open) return
  // Selecting text inside the panel can blur the summary without moving focus.
  const closeOutside = (event: Event) => {
    if (event.target instanceof Node && !panel.contains(event.target)) panel.open = false
  }
  document.addEventListener('pointerdown', closeOutside, true)
  document.addEventListener('focusin', closeOutside, true)
  onCleanup(() => {
    document.removeEventListener('pointerdown', closeOutside, true)
    document.removeEventListener('focusin', closeOutside, true)
  })
})

function closeUsage(event: KeyboardEvent) {
  if (!usagePanel.value?.open) return
  event.stopPropagation()
  usagePanel.value.open = false
}

// 处理建议问题的点击
function handleSuggestionClick(suggestion: string) {
  const input = chatInputRef.value
  if (!input || isLoading.value) return
  // Replace an untouched example, but keep text the user has written.
  const draft = input.inputMessage.trimEnd()
  const replace =
    !draft.trim() ||
    [...props.suggestions, ...props.followUps].some((item) => item.content === draft)
  if (replace) input.inputMessage = suggestion
  else if (!draft.split('\n').some((line) => line.trim() === suggestion)) {
    input.inputMessage = draft + '\n' + suggestion
  }
  nextTick(() => input.focus())
}

// 处理会话历史模态框可见性更新
function handleHistoryModalVisibleUpdate(value: boolean) {
  historyModalVisible.value = value
}

onMounted(() => {
  // 确保消息容器正确初始化并滚动到底部
  scrollToBottom()
})

// 加载选定的会话
async function loadSession(sessionId: string) {
  if (isLoading.value) return
  try {
    isLoading.value = true
    const sessionInfo = await fetchSessionInfo(sessionId)
    if (sessionInfo) {
      currentSessionId.value = sessionId
      resetRequest()
      messages.value = sessionInfo.messages || []
      historyModalVisible.value = false
      // 加载会话后滚动到底部
      await scrollToBottom()
    }
  } catch (error) {
    console.error('加载会话失败:', error)
    message.error(resolvedLabels.value.loadSessionFailed)
  } finally {
    isLoading.value = false
  }
}

function resetRequest() {
  resetRetryState()
  emit('session-changed')
}
</script>

<style scoped lang="less">
.chat-shell {
  --gutter: 24px;
  --ink: #142d3c;
  --muted: #5f7182;
  --line: #e2e9ec;
  --accent: #067961;
  --primary: #07886e;
  --tint: #e6f7f2;
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  color: var(--ink);
  background: white;
  container-type: inline-size;
  :deep(button),
  :deep(summary) {
    cursor: pointer;
    transition:
      color 0.16s,
      background-color 0.16s,
      border-color 0.16s,
      box-shadow 0.16s;
    &:focus-visible {
      outline: 2px solid var(--accent);
      outline-offset: 2px;
    }
    &:disabled {
      cursor: not-allowed;
    }
  }
}
.chat-header {
  display: flex;
  flex: none;
  align-items: center;
  min-height: 68px;
  padding: 12px 14px 12px var(--gutter);
  gap: 6px;
  border-bottom: 1px solid var(--line);
  h2 {
    display: flex;
    align-items: center;
    gap: 10px;
    flex: 1;
    min-width: 0;
    margin: 0;
    font-size: 17px;
    font-weight: 650;
    line-height: 1.2;
    letter-spacing: -0.4px;
    color: var(--ink);
    svg {
      width: 33px;
      flex: none;
    }
  }
  button:where(:not(.remove-action)) {
    display: inline-flex;
    justify-content: center;
    align-items: center;
    height: 36px;
    min-width: 34px;
    gap: 7px;
    padding: 0 7px;
    font-size: 13px;
    font-weight: 500;
    color: #536677;
    border-radius: 11px;
    background: transparent;
    .anticon {
      font-size: 16px;
    }
    &:not(:disabled):hover {
      background-color: #f0f5f6;
      color: var(--ink);
    }
    &:disabled {
      opacity: 0.5;
    }
    &:not(:disabled):active {
      box-shadow: inset 0 2px 4px #162b421c;
    }
  }
  .history {
    border: 1px solid #dfe7e9;
    padding: 0 12px;
    margin-right: 3px;
    color: #384f5c;
  }
  .new-chat {
    color: white;
    background: var(--primary);
    box-shadow:
      0 2px 4px #02766320,
      inset 0 1px #ffffff26;
    padding: 0 14px;
    .anticon {
      font-size: 14px;
    }
    &:not(:disabled):hover {
      background-color: #056d59;
      color: white;
    }
  }
  .divider {
    height: 20px;
    width: 1px;
    background: var(--line);
    margin: 0 4px 0 8px;
  }
}
.chat-footer {
  padding: 0 var(--gutter) max(12px, env(safe-area-inset-bottom));
  flex: none;
}
.composer-hint {
  display: flex;
  min-height: 24px;
  margin: 8px 4px 0;
  font-size: 12px;
  align-items: center;
  color: var(--muted);
  &:not(.has-usage) {
    justify-content: center;
  }
}
.usage {
  position: relative;
  margin-left: auto;
  font-variant-numeric: tabular-nums;
  summary {
    list-style: none;
    display: flex;
    align-items: center;
    gap: 6px;
    border-radius: 6px;
    padding: 2px 4px;
    &::-webkit-details-marker {
      display: none;
    }
    &:hover {
      color: var(--accent);
    }
    .caret {
      font-size: 10px;
      transform: rotate(180deg);
    }
  }
  &[open] .caret {
    transform: none;
  }
}
.usage-panel {
  position: absolute;
  bottom: calc(100% + 6px);
  right: 0;
  z-index: 2;
  width: 178px;
  border-radius: 12px;
  box-shadow: 0 4px 22px #1737471a;
  background: white;
  border: 1px solid var(--line);
  padding: 12px 16px;
  strong,
  b {
    color: var(--ink);
    font-weight: 600;
  }
  span {
    display: flex;
    justify-content: space-between;
    margin-top: 6px;
  }
}
@container (max-width: 510px) {
  .chat-header,
  .chat-footer {
    --gutter: 14px;
  }
  .chat-header {
    min-height: 60px;
    gap: 3px;
    padding-right: 8px;
    h2 {
      font-size: 15px;
      gap: 7px;
      svg {
        width: 28px;
      }
    }
    .new-chat {
      padding: 0 9px;
    }
    .history {
      padding: 0;
      border: none;
    }
    .history .action-text,
    .divider {
      display: none;
    }
  }
  .composer-hint.has-usage > span {
    display: none;
  }
}
@container (max-width: 390px) {
  .chat-header .action-text {
    display: none;
  }
  .chat-header h2 svg {
    width: 24px;
  }
  .chat-header .new-chat {
    margin: 0 2px;
  }
}
@container (max-width: 355px) {
  .chat-header {
    --gutter: 10px;
    gap: 1px;
    padding-right: 5px;
    h2 {
      gap: 5px;
      font-size: 14px;
    }
  }
}
@media (max-height: 640px) {
  .chat-header {
    min-height: 48px;
    padding-block: 6px;
  }
  .chat-footer {
    padding-bottom: 8px;
  }
  .composer-hint:not(.has-usage) {
    display: none;
  }
}
</style>
