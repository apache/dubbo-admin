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

import { flushPromises, mount } from '@vue/test-utils'
import { reactive } from 'vue'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { PROVIDE_INJECT_KEY } from '@/base/enums/ProvideInject'
import UpdateByFormView from './updateByFormView.vue'

const { updateTagRuleAPI, getTagRuleDetailAPI } = vi.hoisted(() => ({
  updateTagRuleAPI: vi.fn(),
  getTagRuleDetailAPI: vi.fn()
}))

vi.mock('@/api/service/traffic', () => ({ updateTagRuleAPI, getTagRuleDetailAPI }))
vi.mock('vue-router', () => ({ useRoute: () => ({ params: { ruleName: 'shop.tag-router' } }) }))

const passThrough = { template: '<div><slot /><slot name="title" /></div>' }
const stubs = {
  'a-flex': passThrough,
  'a-col': passThrough,
  'a-card': passThrough,
  'a-space': passThrough,
  'a-row': passThrough,
  'a-form': passThrough,
  'a-form-item': passThrough,
  'a-tooltip': passThrough,
  'a-affix': passThrough,
  'a-descriptions': passThrough,
  'a-descriptions-item': passThrough,
  'a-tag': passThrough,
  'a-alert': { props: ['message'], template: '<div class="alert">{{ message }}</div>' },
  'a-button': { template: '<button><slot /></button>' },
  'a-switch': true,
  'a-input': true,
  'a-input-number': true,
  'a-radio-group': true,
  'a-table': true,
  'a-select': true,
  'a-textarea': true,
  Icon: true,
  DoubleLeftOutlined: true,
  DoubleRightOutlined: true
}

const mountWithRule = (tagRule: any) => {
  const tabState = reactive({ tagRule })
  const wrapper = mount(UpdateByFormView, {
    global: { stubs, provide: { [PROVIDE_INJECT_KEY.TAB_LAYOUT_STATE]: tabState } }
  })
  return { wrapper, tabState }
}

const confirmButton = (wrapper: any) =>
  wrapper.findAll('button').find((b: any) => b.text().includes('确认'))

describe('tag rule update form', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    updateTagRuleAPI.mockResolvedValue({ code: 200 })
    getTagRuleDetailAPI.mockResolvedValue({ code: 200, data: {} })
  })

  it('keeps the YAML draft and blocks saving when a tag does not fit the form', async () => {
    const tags = [
      { name: 'gray', addresses: ['10.0.0.1:20880'] },
      { name: 'blue', addresses: '10.0.0.2:20880' }
    ]
    const { wrapper, tabState } = mountWithRule({ key: 'shop', enabled: true, tags })
    await flushPromises()

    expect(wrapper.find('.alert').text()).toBe('标签【2】blue 的 addresses 需要是数组')
    const confirm = confirmButton(wrapper)
    expect(confirm.attributes('disabled')).toBeDefined()
    await confirm.trigger('click')
    await (wrapper.vm as any).updateTagRule()
    expect(updateTagRuleAPI).not.toHaveBeenCalled()
    expect(tabState.tagRule.tags).toEqual(tags)
  })

  it('drops the deleted last label after switching back to labels', async () => {
    const { wrapper } = mountWithRule({
      key: 'shop',
      enabled: true,
      tags: [{ name: 'gray', match: [{ key: 'env', value: { exact: 'gray' } }] }]
    })
    await flushPromises()
    const vm = wrapper.vm as any

    vm.deleteLabelItem(0, 0)
    expect(vm.tagList[0].scope.type).toBe('addresses')
    vm.tagList[0].scope.type = 'labels'
    vm.ensureLabelRow(vm.tagList[0])
    await confirmButton(wrapper).trigger('click')
    await flushPromises()

    expect(updateTagRuleAPI).toHaveBeenCalledTimes(1)
    expect(updateTagRuleAPI.mock.calls[0][1].tags).toEqual([{ name: 'gray', match: [] }])
  })
})
