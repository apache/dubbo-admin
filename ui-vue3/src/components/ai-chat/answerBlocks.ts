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

import type MarkdownIt from 'markdown-it'

export type AnswerPart =
  | { type: 'markdown'; html: string }
  | {
      type: 'container'
      tag: 'ol' | 'ul' | 'li' | 'blockquote'
      start?: string
      children: AnswerPart[]
    }
  | { type: 'code'; html: string; source: string; language: string }

type AnswerBlock = AnswerPart | { type: 'checklist'; items: string[] }

// Keep MarkdownIt's escaping, reference resolution and highlighting. Only open
// up the list/quote hierarchy when a nested block needs its own copy control.
export function answerBlocks(md: MarkdownIt, source: string): AnswerBlock[] {
  const env = {}
  const tokens = md.parse(source, env)
  const render = (slice: typeof tokens) => md.renderer.render(slice, md.options, env)
  const blocks: AnswerBlock[] = []
  const containers: AnswerPart[][] = []
  const current = () => containers[containers.length - 1] ?? blocks
  const hasNestedCode = tokens.some(
    (t) => t.level > 0 && (t.type === 'fence' || t.type === 'code_block')
  )
  let start = 0
  function flush(end: number) {
    if (end > start) current().push({ type: 'markdown', html: render(tokens.slice(start, end)) })
  }

  for (let i = 0; i < tokens.length; i++) {
    const token = tokens[i]
    if (token.type === 'fence' || token.type === 'code_block') {
      flush(i)
      current().push({
        type: 'code',
        html: render([token]),
        source: token.content,
        language: token.info.trim().split(/\s+/)[0]
      })
      start = i + 1
      continue
    }
    if (
      token.level === 0 &&
      token.type === 'ordered_list_open' &&
      token.attrGet('start') === null
    ) {
      // Only simple one-paragraph rows can be turned into checklist items.
      // Preserve complex lists, nested blocks and deliberate numbering as-is.
      const items: string[] = []
      let end = i + 1
      while (
        tokens[end]?.type === 'list_item_open' &&
        tokens[end + 1]?.type === 'paragraph_open' &&
        tokens[end + 2]?.type === 'inline' &&
        tokens[end + 3]?.type === 'paragraph_close' &&
        tokens[end + 4]?.type === 'list_item_close'
      ) {
        items.push(render([tokens[end + 2]]))
        end += 5
      }
      if (items.length >= 2 && tokens[end]?.type === 'ordered_list_close') {
        flush(i)
        blocks.push({ type: 'checklist', items })
        start = end + 1
        i = end
        continue
      }
    }

    const tag = token.tag
    if (hasNestedCode && (tag === 'ol' || tag === 'ul' || tag === 'li' || tag === 'blockquote')) {
      flush(i)
      if (token.nesting === 1) {
        const children: AnswerPart[] = []
        current().push({
          type: 'container',
          tag,
          start: token.attrGet('start') ?? undefined,
          children
        })
        containers.push(children)
      } else {
        containers.pop()
      }
      start = i + 1
    }
  }
  flush(tokens.length)
  return blocks
}
