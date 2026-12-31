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

import type { ChatMessage } from './types'

export interface LocalAnswer {
  question: ChatMessage
  answer: ChatMessage
  position: number
  precedingIds: string[]
}

function finalReply(row?: ChatMessage) {
  return row?.role === 'assistant' && !!row.content.trim() && (!row.type || row.type === 'normal')
}

// A disconnected stream may still complete on the server. Keep the IDs of
// those attempts back to the last complete pair, without retaining their text.
export function precedingQuestionIds(rows: ChatMessage[]) {
  const ids: string[] = []
  for (let i = rows.length - 1; i >= 0; i--) {
    const row = rows[i]
    if (row.role !== 'user') continue
    ids.push(row.serverId ?? row.id)
    if (finalReply(rows[i + 1])) break
  }
  return ids
}

export function isCompleted(rows: ChatMessage[], userId?: string) {
  return (
    !!userId &&
    rows.some(
      (row, i) =>
        row.role === 'user' && (row.serverId ?? row.id) === userId && finalReply(rows[i + 1])
    )
  )
}

// GET returns completed pairs. Keep the component keys of any pairs that
// have just acquired their persistent IDs. Never match repeated questions by text.
export function reconcileHistory(
  history: ChatMessage[],
  current: ChatMessage[],
  local: LocalAnswer[]
) {
  const pairs = new Map<string, [string, string]>()
  current.forEach((q, i) => {
    if (q.role === 'user' && finalReply(current[i + 1])) {
      pairs.set(q.serverId ?? q.id, [q.id, current[i + 1].id])
    }
  })
  const saved = new Map<string, number>()
  const messages = history.map((row, i) => {
    const question = row.role === 'user' ? row : history[i - 1]
    if (question?.role !== 'user') return row
    if (finalReply(row)) saved.set(question.id, i + 1)
    const keys = pairs.get(question.id)
    if (!keys) return row
    const id = keys[row.role === 'user' ? 0 : 1]
    return id === row.id ? row : { ...row, id, serverId: row.id }
  })
  // A partial or local-only answer is superseded by its completed pair.
  const remaining = local.filter(({ question }) => !saved.has(question.serverId ?? question.id))
  // Positions count server rows. Account for earlier unconfirmed pairs once,
  // and use confirmed IDs when the server did not report a turn count.
  let historyEnd = 0
  remaining.forEach(({ question, answer, position, precedingIds }, index) => {
    for (const id of precedingIds) historyEnd = Math.max(historyEnd, saved.get(id) ?? 0)
    historyEnd = Math.max(historyEnd, position)
    messages.splice(historyEnd + index * 2, 0, question, answer)
  })
  return { messages, remaining }
}
