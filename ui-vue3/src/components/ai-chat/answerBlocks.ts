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

type AnswerBlock =
  | { type: 'markdown'; html: string }
  | { type: 'checklist'; items: string[] }
  | { type: 'code'; html: string; source: string; language: string }

// Keep the existing Markdown renderer (including HTML escaping, references
// and syntax highlighting). Only split at complete, top-level block boundaries.
export function answerBlocks(md: MarkdownIt, source: string): AnswerBlock[] {
  const env = {}
  const tokens = md.parse(source, env)
  const render = (slice: typeof tokens) => md.renderer.render(slice, md.options, env)
  const blocks: AnswerBlock[] = []
  let start = 0
  function flush(end: number) {
    if (end > start) blocks.push({ type: 'markdown', html: render(tokens.slice(start, end)) })
  }

  for (let i = 0; i < tokens.length; i++) {
    const token = tokens[i]
    if (token.level !== 0) continue
    if (token.type === 'fence' || token.type === 'code_block') {
      flush(i)
      blocks.push({
        type: 'code',
        html: render([token]),
        source: token.content,
        language: token.info.trim().split(/\s+/)[0]
      })
      start = i + 1
    } else if (token.type === 'ordered_list_open' && !token.attrGet('start')) {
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
      if (items.length < 2 || tokens[end]?.type !== 'ordered_list_close') continue
      flush(i)
      blocks.push({ type: 'checklist', items })
      start = end + 1
      i = end
    }
  }
  flush(tokens.length)
  return blocks
}
