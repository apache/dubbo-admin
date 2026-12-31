/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements.  See the NOTICE file distributed with
 * this work for additional information regarding copyright ownership.
 * The ASF licenses this file to You under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with
 * the License.  You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

export interface Session {
  session_id: string
  created_at: string
  updated_at: string
  message_count?: number
  status: string
}

export interface ChatMessage {
  // The render key stays stable even when a local turn appears in history.
  id: string
  serverId?: string
  content: string
  role: 'user' | 'assistant'
  timestamp: number
  type?: 'normal' | 'error' | 'partial_error'
}

export interface ChatResponse {
  data: {
    session_id: string
    messages: ChatMessage[]
  }
}

// Adapters without stable history IDs may still return a bare stream.
export type ChatReply =
  | ReadableStream<Uint8Array>
  | {
      stream: ReadableStream<Uint8Array>
      userMessageId: string
      completedTurns?: number
    }

/**
 * Normalized transport contract consumed by the reusable drawer.
 * Backend-specific URLs, headers, and payload formats belong in an adapter.
 */
export interface ChatService<TContext = unknown> {
  createSession(signal?: AbortSignal, creationKey?: string): Promise<string>
  getSessions?(signal?: AbortSignal): Promise<Session[]>
  getSessionInfo?(sessionId: string, signal?: AbortSignal): Promise<ChatResponse>
  deleteSession?(sessionId: string, signal?: AbortSignal): Promise<void>
  sendChatMessage(
    message: string,
    sessionId?: string,
    context?: TContext,
    idempotencyKey?: string,
    signal?: AbortSignal
  ): Promise<ChatReply>
}

export interface ChatSuggestion {
  icon: string
  iconColor: string
  title: string
  content: string
}

export interface AIChatLabels {
  title: string
  welcomeMessage: string
  welcomeTagline: string
  inputTokens: string
  outputTokens: string
  totalTokens: string
  newChat: string
  history: string
  clearHistory: string
  clearHistoryConfirm: string
  deleteConversation: string
  cancel: string
  placeholder: string
  thinking: string
  errorTitle: string
  retry: string
  historyTitle: string
  emptyHistory: string
  session: string
  messageCount: string
  newSession: string
  delete: string
  createSessionFailed: string
  createSessionUnavailable: string
  sessionDeleted: string
  deleteSessionFailed: string
  noRetryMessage: string
  waitForResponse: string
  messageTooLarge: string
  unknownStreamError: string
  parseStreamError: string
  requestFailed: string
  stopReply: string
  replyTimedOut: string
  replyStopped: string
  retryTarget: string
  noRetryContext: string
  anotherDraft: string
  toolProgress: string
  unavailableSession: string
  retrySelection: string
  networkError: string
  serverError: string
  persistenceDegraded: string
  processingError: string
  historyCleared: string
  newChatCreated: string
  loadSessionFailed: string
}

export const DEFAULT_AI_CHAT_LABELS: AIChatLabels = {
  title: 'AI Assistant',
  welcomeMessage: 'Ask a question to start a conversation.',
  welcomeTagline: 'Suggested questions',
  inputTokens: 'Input tokens',
  outputTokens: 'Output tokens',
  totalTokens: 'Total tokens',
  newChat: 'New chat',
  history: 'History',
  clearHistory: 'Clear current chat',
  clearHistoryConfirm:
    'All messages in this conversation will be deleted. This cannot be undone. Other conversations will be kept.',
  deleteConversation: 'Delete conversation',
  cancel: 'Cancel',
  placeholder: 'Ask a question. Press Shift + Enter for a new line.',
  thinking: 'Thinking...',
  errorTitle: 'Something went wrong',
  retry: 'Retry',
  historyTitle: 'Conversation history',
  emptyHistory: 'No conversation history',
  session: 'Session',
  messageCount: 'Messages',
  newSession: 'New session',
  delete: 'Delete',
  createSessionFailed: 'Failed to create a session',
  createSessionUnavailable: 'Unable to create a session. Please try again later.',
  sessionDeleted: 'Session deleted',
  deleteSessionFailed: 'Failed to delete the session',
  noRetryMessage: 'There is no message to retry',
  waitForResponse: 'Wait for the current response to finish',
  messageTooLarge: 'The message exceeds the 8 MiB limit. Shorten or split it before sending.',
  unknownStreamError: 'An unknown error occurred while processing the response',
  parseStreamError: 'Failed to parse the server response',
  requestFailed: 'Failed to send the message. Please try again later.',
  stopReply: 'Stop receiving',
  replyTimedOut: 'The reply timed out. Please retry.',
  replyStopped:
    'Stopped receiving. The assistant may still be running. Check history for the result.',
  noRetryContext: 'No project or task selected',
  anotherDraft:
    'The chat is unavailable. Your draft is safe. Select New chat to switch to your other draft.',
  retryTarget: 'Retry original question',
  toolProgress: 'Using tools…',
  unavailableSession:
    'The previous chat is unavailable. Review your draft before sending it in the new chat.',
  retrySelection:
    'The previous selection is unavailable. Retry the original request or choose a new context.',
  networkError: 'Network connection failed. Check your connection and retry.',
  serverError: 'The server returned an error. Please try again later.',
  persistenceDegraded:
    'The answer was generated, but a storage error occurred. Check the conversation history before continuing.',
  processingError: 'Sorry, an error occurred while processing the message.',
  historyCleared: 'Current conversation cleared',
  newChatCreated: 'New chat created',
  loadSessionFailed: 'Failed to load the session'
}
