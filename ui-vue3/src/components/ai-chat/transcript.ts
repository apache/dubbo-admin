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
}

function finalReply(row?: ChatMessage) {
  return row?.role === 'assistant' && !!row.content.trim() && (!row.type || row.type === 'normal')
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
  const saved = new Set<string>()
  const messages = history.map((row, i) => {
    const question = row.role === 'user' ? row : history[i - 1]
    if (question?.role !== 'user') return row
    if (row.role === 'assistant' && finalReply(row)) saved.add(question.id)
    const keys = pairs.get(question.id)
    if (!keys) return row
    const id = keys[row.role === 'user' ? 0 : 1]
    return id === row.id ? row : { ...row, id, serverId: row.id }
  })
  // A storage warning can mean either a repaired write or an unsaved
  // answer. Retain only unconfirmed pairs, even across a session switch.
  const remaining = local.filter(({ question }) => !saved.has(question.serverId ?? question.id))
  for (const { question, answer, position } of remaining) {
    messages.splice(position, 0, question, answer)
  }
  return { messages, remaining }
}
