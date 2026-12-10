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
import { beforeEach, describe, expect, it, vi } from 'vitest'
import Debug from './debug.vue'

const { invoke } = vi.hoisted(() => ({ invoke: vi.fn() }))
vi.mock('vue-router', () => ({ useRoute: () => ({ params: { pathId: 'example.UserService' } }) }))
vi.mock('@/stores/mesh', () => ({ useMeshStore: () => ({ mesh: 'test-mesh' }) }))
vi.mock('ant-design-vue', () => ({ message: { warning: vi.fn(), error: vi.fn() } }))
vi.mock('@ant-design/icons-vue', () => ({
  ClockCircleOutlined: { template: '<span />' },
  EditOutlined: { template: '<span />' },
  MinusCircleOutlined: { template: '<span />' },
  PlusOutlined: { template: '<span />' }
}))
vi.mock('@/components/editor/MonacoEditor.vue', () => ({
  default: {
    props: ['modelValue', 'editorId'],
    template: '<pre :data-editor="editorId">{{ modelValue }}</pre>'
  }
}))
vi.mock('@/api/service/service', () => ({
  getServiceProviderInstancesAPI: vi
    .fn()
    .mockResolvedValue({ data: [{ name: 'provider-1', appName: 'app', ip: '127.0.0.1' }] }),
  getServiceMethodsAPI: vi.fn().mockResolvedValue({
    data: [{ methodName: 'getUser', signature: '->example.User', parameterTypes: [] }]
  }),
  getServiceMethodDetailAPI: vi.fn().mockResolvedValue({
    data: {
      methodName: 'getUser',
      signature: '->example.User',
      parameterTypes: [],
      parameters: [],
      returnType: 'example.User',
      types: []
    }
  }),
  serviceGenericInvokeAPI: invoke
}))

const container = { template: '<div><slot /></div>' }
const stubs = {
  'a-card': container,
  'a-typography-text': container,
  'a-spin': container,
  'a-tabs': container,
  'a-tab-pane': container,
  'a-row': container,
  'a-col': container,
  'a-tree': true,
  'a-input': true,
  'a-empty': true,
  'a-select': true,
  'a-input-number': true,
  'a-tag': container,
  'a-space': container,
  'a-alert': {
    props: ['message'],
    template: '<aside>{{ message }}<slot name="description" /></aside>'
  },
  'a-button': { props: ['disabled'], template: '<button :disabled="disabled"><slot /></button>' },
  'a-modal': true
}

async function openDebug() {
  const wrapper = mount(Debug, { global: { stubs } })
  await flushPromises()
  return wrapper
}

async function submit(wrapper: Awaited<ReturnType<typeof openDebug>>) {
  const button = wrapper.findAll('button').find((button) => button.text() === '发起请求')!
  await button.trigger('click')
  await flushPromises()
}

describe('generic invoke result display', () => {
  beforeEach(() => invoke.mockReset())

  it('shows the SDK typed result, target and JSON', async () => {
    invoke.mockResolvedValue({
      data: {
        elapsedMs: 12,
        rawResult: { name: 'snap' },
        resultKind: 'typed',
        targetType: 'example.User'
      }
    })
    const wrapper = await openDebug()
    await submit(wrapper)
    expect(wrapper.text()).toContain('成功')
    expect(wrapper.text()).toContain('Typed result')
    expect(wrapper.text()).toContain('返回类型: example.User')
    expect(wrapper.get('[data-editor="responseEditor-0"]').text()).toContain('"name": "snap"')
    wrapper.unmount()
  })

  it('shows Java class and message, and clears them on the next success', async () => {
    invoke.mockRejectedValueOnce({
      code: 'InternalError',
      errorType: 'business_exception',
      exceptionClass: 'com.example.UserNotFoundException',
      exceptionMessage: '用户不存在'
    })
    const wrapper = await openDebug()
    await submit(wrapper)
    expect(wrapper.get('aside').text()).toContain('business_exception')
    expect(wrapper.get('aside').text()).toContain('异常类: com.example.UserNotFoundException')
    expect(wrapper.get('aside').text()).toContain('异常信息: 用户不存在')
    invoke.mockResolvedValueOnce({
      data: { rawResult: null, resultKind: 'generic', targetType: 'example.User' }
    })
    await submit(wrapper)
    expect(wrapper.find('aside').exists()).toBe(false)
    expect(wrapper.text()).toContain('泛化结果')
    expect(wrapper.get('[data-editor="responseEditor-0"]').text()).toBe('null')
    wrapper.unmount()
  })

  it.each(['', undefined])('preserves an empty Java message (%s)', async (exceptionMessage) => {
    invoke.mockRejectedValueOnce({
      errorType: 'business_exception',
      exceptionClass: 'java.lang.NullPointerException',
      exceptionMessage,
      message: 'generic invoke failed, please check server logs'
    })
    const wrapper = await openDebug()
    await submit(wrapper)
    expect(wrapper.get('aside').text()).toContain('异常类: java.lang.NullPointerException')
    expect(wrapper.get('aside').text()).toContain('异常信息: （无异常消息）')
    expect(wrapper.get('aside').text()).not.toContain('generic invoke failed')
    wrapper.unmount()
  })

  it.each(['timeout', 'serialization_error', 'validation_error'])(
    'shows %s without a Java class',
    async (errorType) => {
      invoke.mockRejectedValueOnce({ errorType, message: 'specific error' })
      const wrapper = await openDebug()
      await submit(wrapper)
      expect(wrapper.get('aside').text()).toContain(errorType)
      expect(wrapper.get('aside').text()).toContain('specific error')
      expect(wrapper.get('aside').text()).not.toContain('异常类:')
      expect(wrapper.text()).not.toContain('成功')
      wrapper.unmount()
    }
  )
})
