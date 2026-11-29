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

import { describe, expect, it } from 'vitest'
import {
  ensureLabelRow,
  formItemToTag,
  hasIncompleteLabel,
  INCOMPLETE_LABEL_ERROR,
  tagsShapeError,
  tagsSubmitError,
  tagToFormItem,
  type Tag
} from './tagFormItem'

describe('tag rule form mapping', () => {
  it('keeps the addresses of a tag across an edit round-trip', () => {
    const tag: Tag = { name: 'gray', match: [], addresses: ['0.0.0.0:20001', '0.0.0.0:20002'] }
    const item = tagToFormItem(tag)
    expect(item.scope.type).toBe('addresses')
    expect(formItemToTag(item)).toEqual(tag)
  })

  it('keeps labels and addresses of a tag that has both', () => {
    const tag: Tag = {
      name: 'gray',
      match: [{ key: 'env', value: { exact: 'gray' } }],
      addresses: ['0.0.0.0:20001']
    }
    const item = tagToFormItem(tag)
    expect(item.scope.type).toBe('labels')
    expect(formItemToTag(item)).toEqual(tag)
  })

  it('opens a tag without match', () => {
    expect(() => tagToFormItem({ name: 'gray', addresses: ['0.0.0.0:20001'] })).not.toThrow()
  })

  it('splits addresses typed with either comma', () => {
    const item = tagToFormItem({ name: 'gray' })
    item.scope.addresses.addressesStr = '0.0.0.0:20001， 0.0.0.0:20002,'
    expect(formItemToTag(item).addresses).toEqual(['0.0.0.0:20001', '0.0.0.0:20002'])
  })

  it('drops the labels hidden by the address editor', () => {
    const item = tagToFormItem({ name: 'gray', match: [{ key: 'env', value: { exact: 'gray' } }] })
    item.scope.type = 'addresses' // the user switched to the address editor
    item.scope.addresses.addressesStr = '10.0.0.1:20880'
    expect(formItemToTag(item)).toEqual({ name: 'gray', match: [], addresses: ['10.0.0.1:20880'] })
  })

  it('omits addresses that were not filled in', () => {
    expect(formItemToTag(tagToFormItem({ name: 'gray' }))).toEqual({ name: 'gray', match: [] })
  })
})

describe('incomplete tags', () => {
  it('loads a match without a value instead of throwing', () => {
    const item = tagToFormItem({
      name: 'gray',
      match: [
        { key: 'env' },
        { key: 'zone', value: null },
        { key: 'app', value: { exact: 'demo' } }
      ]
    })
    expect(item.scope.labels).toEqual([
      { myKey: 'env', condition: '', value: '' },
      { myKey: 'zone', condition: '', value: '' },
      { myKey: 'app', condition: 'exact', value: 'demo' }
    ])
    expect(hasIncompleteLabel([item])).toBe(true)
  })

  it('gives a labels form item without labels a row to fill in', () => {
    const item = tagToFormItem({ name: 'gray', addresses: ['10.0.0.1:20880'] })
    expect(item.scope.type).toBe('addresses')
    item.scope.type = 'labels'
    ensureLabelRow(item)
    expect(item.scope.labels).toEqual([{ myKey: '', condition: 'exact', value: '' }])
    ensureLabelRow(item)
    expect(item.scope.labels).toHaveLength(1)
  })

  it('leaves unused placeholder labels out of the saved tag', () => {
    const item = tagToFormItem({ name: 'gray', addresses: ['10.0.0.1:20880'] })
    item.scope.type = 'labels'
    ensureLabelRow(item)
    expect(formItemToTag(item)).toEqual({ name: 'gray', match: [], addresses: ['10.0.0.1:20880'] })
    expect(hasIncompleteLabel([item])).toBe(false)
  })
})

describe('tag structure checks', () => {
  it('names the tag whose addresses are not a list', () => {
    const tags = [
      { name: 'gray', addresses: ['10.0.0.1:20880'] },
      { name: 'blue', addresses: '10.0.0.1:20880' }
    ]
    expect(tagsShapeError(tags)).toBe('标签【2】blue 的 addresses 需要是数组')
  })

  it('accepts tags that fit the form', () => {
    expect(tagsShapeError(undefined)).toBe('')
    expect(tagsShapeError([{ name: 'gray', match: [{ key: 'env' }] }])).toBe('')
  })

  it('reports a non-list match and non-list tags', () => {
    expect(tagsShapeError([{ name: 'gray', match: { key: 'env' } }])).toBe(
      '标签【1】gray 的 match 需要是数组'
    )
    expect(tagsShapeError({ name: 'gray' })).toBe('tags 需要是数组')
  })

  it('keeps only the key of a label without a condition', () => {
    const item = tagToFormItem({ name: 'gray' })
    item.scope.labels = [{ myKey: 'env', condition: '', value: '' }]
    expect(formItemToTag(item)).toEqual({ name: 'gray', match: [{ key: 'env' }] })
  })

  it('rejects YAML matches without a condition like the form does', () => {
    expect(tagsSubmitError([{ name: 'gray', match: [{ key: 'env' }] }])).toBe(
      INCOMPLETE_LABEL_ERROR
    )
    expect(tagsSubmitError([{ name: 'gray', match: [{ key: 'env', value: { '': '' } }] }])).toBe(
      INCOMPLETE_LABEL_ERROR
    )
    expect(
      tagsSubmitError([{ name: 'gray', match: [{ key: 'env', value: { exact: 'gray' } }] }])
    ).toBe('')
    expect(tagsSubmitError([{ name: 'gray', addresses: '10.0.0.1:20880' }])).toBe(
      '标签【1】gray 的 addresses 需要是数组'
    )
  })
})
