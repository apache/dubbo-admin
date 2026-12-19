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

import { flushPromises, shallowMount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ServiceMethodDetail } from '@/types/api'
import ServiceDebugTab from './debug.vue'

const { request } = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('@/base/http/request', () => ({ default: request }))

const api = vi.hoisted(() => ({
  getServiceProviderInstancesAPI: vi.fn(),
  getServiceMethodsAPI: vi.fn(),
  getServiceMethodDetailAPI: vi.fn(),
  serviceGenericInvokeAPI: vi.fn()
}))

vi.mock('@/api/service/service', () => api)
vi.mock('vue-router', () => ({
  useRoute: () => ({ params: { pathId: 'org.apache.dubbo.samples.UserService' } })
}))
vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key })
}))
vi.mock('@/stores/mesh', () => ({ useMeshStore: () => ({ mesh: 'default' }) }))
vi.mock('ant-design-vue', () => ({
  Empty: { PRESENTED_IMAGE_SIMPLE: 'simple' },
  message: { warning: vi.fn(), error: vi.fn(), success: vi.fn() }
}))
// Keep Monaco's browser runtime out of the test; inspect its actual v-model input.
vi.mock('@/components/editor/MonacoEditor.vue', () => ({
  default: { name: 'MonacoEditor', template: '<div />' }
}))

const editorStub = {
  props: ['modelValue', 'editorId'],
  template:
    '<textarea :data-editor="editorId" :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)" />'
}
const stubs = Object.fromEntries(
  [
    'a-card',
    'a-typography-text',
    'a-spin',
    'a-empty',
    'a-tabs',
    'a-tab-pane',
    'a-row',
    'a-col',
    'a-tree',
    'a-tag',
    'a-select',
    'a-input-number',
    'a-button',
    'a-modal',
    'a-input'
  ].map((name) => [name, true])
)

let wrapper: ReturnType<typeof shallowMount> | undefined

beforeEach(() => {
  vi.resetAllMocks()
  api.getServiceProviderInstancesAPI.mockResolvedValue({
    data: [{ name: 'dubbo-provider-0', appName: 'provider', ip: '127.0.0.1' }]
  })
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
})

function mountDebug() {
  wrapper = shallowMount(ServiceDebugTab, {
    global: {
      mocks: { $t: (key: string) => key },
      renderStubDefaultSlot: true,
      stubs: { ...stubs, MonacoEditor: editorStub }
    }
  })
  return wrapper
}

async function mountDetail(parameterTypes: string[], types: ServiceMethodDetail['types'] = []) {
  const detail: ServiceMethodDetail = {
    methodName: 'query',
    signature: `${parameterTypes.join(',')}->org.apache.demo.UserDTO`,
    parameterTypes,
    parameters: parameterTypes.map((type, index) => ({ name: `arg${index}`, type })),
    returnType: 'org.apache.demo.UserDTO',
    types
  }
  api.getServiceMethodsAPI.mockResolvedValue({
    data: [{ methodName: detail.methodName, signature: detail.signature, parameterTypes }]
  })
  api.getServiceMethodDetailAPI.mockResolvedValue({ data: detail })
  const mounted = mountDebug()
  await flushPromises()
  expect(api.getServiceMethodDetailAPI).toHaveBeenCalledWith({
    serviceName: 'org.apache.dubbo.samples.UserService',
    methodName: 'query',
    signature: detail.signature,
    providerAppName: 'provider',
    group: undefined,
    version: undefined
  })
  return mounted
}

async function requestTemplate(parameterTypes: string[], types: ServiceMethodDetail['types'] = []) {
  const mounted = await mountDetail(parameterTypes, types)
  return JSON.parse(
    mounted.get<HTMLTextAreaElement>('[data-editor="requestEditor-0"]').element.value
  )
}

describe('ServiceDebugTab request templates', () => {
  it.each(['char', 'java.lang.Character'])('generates "a" for %s', async (type) => {
    expect(await requestTemplate([type])).toEqual(['a'])
  })

  it.each(['String', 'java.lang.String'])('keeps the empty string for %s', async (type) => {
    expect(await requestTemplate([type])).toEqual([''])
  })

  it.each(['boolean', 'java.lang.Boolean'])('keeps false for %s', async (type) => {
    expect(await requestTemplate([type])).toEqual([false])
  })

  it('keeps zero for int', async () => {
    expect(await requestTemplate(['int'])).toEqual([0])
  })

  it('fills fixed Go arrays and keeps slices empty', async () => {
    expect(await requestTemplate(['[3]int32', '[]int32'])).toEqual([[0, 0, 0], []])
  })

  it.each(['char[]', 'java.lang.String[]'])(
    'keeps an empty array for %s metadata',
    async (type) => {
      expect(
        await requestTemplate(
          [type],
          [{ type, properties: {}, items: [type.slice(0, -2)], enums: [] }]
        )
      ).toEqual([[]])
    }
  )

  it('recursively generates custom objects from metadata', async () => {
    expect(
      await requestTemplate(
        ['example.Request'],
        [
          {
            type: 'example.Request',
            properties: { profile: 'example.Profile', enabled: 'java.lang.Boolean' },
            items: [],
            enums: []
          },
          {
            type: 'example.Profile',
            properties: { name: 'java.lang.String', age: 'int' },
            items: [],
            enums: []
          }
        ]
      )
    ).toEqual([{ profile: { name: '', age: 0 }, enabled: false }])
  })

  it('keeps the first enum value from metadata', async () => {
    expect(
      await requestTemplate(
        ['example.Status'],
        [{ type: 'example.Status', properties: {}, items: [], enums: ['ACTIVE', 'INACTIVE'] }]
      )
    ).toEqual(['ACTIVE'])
  })

  it.each(['char', 'java.lang.Character'])(
    'generates a single %s inside nested objects',
    async (type) => {
      expect(
        await requestTemplate(
          ['example.Request'],
          [
            {
              type: 'example.Request',
              properties: { profile: 'example.Profile' },
              items: [],
              enums: []
            },
            { type: 'example.Profile', properties: { initial: type }, items: [], enums: [] }
          ]
        )
      ).toEqual([{ profile: { initial: 'a' } }])
    }
  )

  it('preserves uint64 digits when formatting and submitting the request', async () => {
    const mounted = await mountDetail(['uint64'])
    const editor = mounted.get<HTMLTextAreaElement>('[data-editor="requestEditor-0"]')
    await editor.setValue('[18446744073709551615]')
    await mounted.get('.pane-actions .text-action').trigger('click')
    expect(editor.element.value).toBe('[\n  18446744073709551615\n]')
    api.serviceGenericInvokeAPI.mockResolvedValue({ data: { rawResult: null } })
    await mounted.get('.invoke-btn').trigger('click')
    expect(api.serviceGenericInvokeAPI).toHaveBeenCalledWith(
      expect.objectContaining({ args: editor.element.value })
    )
  })

  it('passes the selected signature and generated args to invoke and displays rawResult', async () => {
    const mounted = await mountDetail(['java.lang.String'])
    const result = { id: '1001', name: 'Alice', age: 18 }
    api.serviceGenericInvokeAPI.mockResolvedValue({ data: { elapsedMs: 12, rawResult: result } })

    await mounted.get('.invoke-btn').trigger('click')
    await flushPromises()

    expect(api.serviceGenericInvokeAPI).toHaveBeenCalledWith({
      mesh: 'default',
      instanceName: 'dubbo-provider-0',
      serviceName: 'org.apache.dubbo.samples.UserService',
      methodName: 'query',
      signature: 'java.lang.String->org.apache.demo.UserDTO',
      args: JSON.stringify([''], null, 2),
      group: undefined,
      version: undefined,
      timeoutMs: 3000,
      attachments: undefined
    })
    expect(
      JSON.parse(mounted.get<HTMLTextAreaElement>('[data-editor="responseEditor-0"]').element.value)
    ).toEqual(result)
  })

  it('switches query overloads without mixing detail signatures, templates or invoke args', async () => {
    const details: ServiceMethodDetail[] = ['java.lang.String', 'char'].map((type) => ({
      methodName: 'query',
      signature: `${type}->org.apache.demo.UserDTO`,
      parameterTypes: [type],
      parameters: [{ name: 'arg0', type }],
      returnType: 'org.apache.demo.UserDTO',
      types: []
    }))
    const results = [
      { id: '1001', name: 'Alice', age: 18 },
      { id: '1002', name: 'Bob', age: 20 }
    ]
    api.getServiceMethodsAPI.mockResolvedValue({ data: details })
    api.getServiceMethodDetailAPI.mockImplementation(async ({ signature }) => ({
      data: details.find((detail) => detail.signature === signature)
    }))
    const mounted = mountDebug()
    await flushPromises()

    for (const index of [0, 1, 0]) {
      if (api.serviceGenericInvokeAPI.mock.calls.length > 0) {
        await mounted.findAll('.method-item')[index].trigger('click')
        await flushPromises()
      }
      const detail = details[index]
      const args = index === 0 ? [''] : ['a']
      expect(api.getServiceMethodDetailAPI).toHaveBeenLastCalledWith({
        serviceName: 'org.apache.dubbo.samples.UserService',
        methodName: 'query',
        signature: detail.signature,
        providerAppName: 'provider',
        group: undefined,
        version: undefined
      })
      expect(
        JSON.parse(
          mounted.get<HTMLTextAreaElement>(`[data-editor="requestEditor-${index}"]`).element.value
        )
      ).toEqual(args)
      api.serviceGenericInvokeAPI.mockResolvedValue({
        data: { elapsedMs: 12, rawResult: results[index] }
      })
      await mounted.get('.invoke-btn').trigger('click')
      await flushPromises()
      expect(api.serviceGenericInvokeAPI).toHaveBeenLastCalledWith(
        expect.objectContaining({
          methodName: 'query',
          signature: detail.signature,
          args: JSON.stringify(args, null, 2)
        })
      )
      expect(
        JSON.parse(
          mounted.get<HTMLTextAreaElement>(`[data-editor="responseEditor-${index}"]`).element.value
        )
      ).toEqual(results[index])
    }
    expect(api.getServiceMethodDetailAPI).toHaveBeenCalledTimes(3)
    expect(api.serviceGenericInvokeAPI).toHaveBeenCalledTimes(3)
  })
})

it('retains quoted and numeric tokens and rejects invalid editor JSON before posting', async () => {
  const { serviceGenericInvokeAPI } =
    await vi.importActual<typeof import('@/api/service/service')>('@/api/service/service')
  const envelope = {
    mesh: 'mesh',
    instanceName: 'instance',
    serviceName: 'Service',
    methodName: 'echo',
    signature: 'long->void'
  }
  for (const args of [
    '["9223372036854775807"]',
    '[9223372036854775807]',
    '{"id":9223372036854775806.9}'
  ]) {
    await serviceGenericInvokeAPI({ ...envelope, args })
    const { data, headers } = request.mock.lastCall![0]
    expect(data).toContain('"args":' + (args.startsWith('[') ? args : `[${args}]`))
    expect(headers['Content-Type']).toBe('application/json')
  }
  expect(() => serviceGenericInvokeAPI({ ...envelope, args: '[1], "args": []' })).toThrow(
    SyntaxError
  )
  expect(request).toHaveBeenCalledTimes(3)
})

it('binds the template, submission and field errors to the active overload', async () => {
  const methods = ['long', 'User'].map((type) => ({
    methodName: 'echo',
    parameterTypes: [type],
    signature: type + '->void'
  }))
  const types = [
    { type: 'User', properties: { profile: 'Profile', role: 'Role', ids: 'map[string]int64' } },
    { type: 'Profile', properties: { id: 'long' } },
    { type: 'Role', enums: ['ADMIN', 'USER'] }
  ]
  let resolveFirst!: (res: unknown) => void
  const delayed = new Promise((resolve) => {
    resolveFirst = resolve
  })
  const reason = 'user.profile.id: expected long, got missing (required field)'
  request.mockImplementation(({ url, params }) => {
    if (url.endsWith('/methods')) return { data: methods }
    if (url.endsWith('/provider-instances')) return { data: [{ name: 'instance', appName: 'app' }] }
    if (url.endsWith('/detail')) {
      if (params.signature === methods[0].signature) return delayed
      return { data: { ...methods[1], types } }
    }
    return Promise.reject({ code: 'InvalidArgument', message: reason })
  })
  const service =
    await vi.importActual<typeof import('@/api/service/service')>('@/api/service/service')
  for (const name of Object.keys(api) as (keyof typeof api)[]) {
    api[name].mockImplementation(service[name])
  }
  const wrapper = mountDebug()
  await flushPromises()
  expect(wrapper.findAll('.method-name').map((item) => item.text())).toEqual([
    'echo(long)',
    'echo(User)'
  ])
  await wrapper.findAll('.method-item')[1].trigger('click')
  await flushPromises()
  resolveFirst({ data: { ...methods[0], types: [] } })
  await flushPromises()
  const editor = wrapper.get<HTMLTextAreaElement>('[data-editor="requestEditor-1"]')
  expect(JSON.parse(editor.element.value)).toEqual([
    { profile: { id: '0' }, role: 'ADMIN', ids: {} }
  ])
  expect(request).toHaveBeenCalledWith(
    expect.objectContaining({
      params: expect.objectContaining({ providerAppName: 'app', signature: methods[1].signature })
    })
  )
  const args = '[{"profile":{},"role":"ADMIN","ids":{}}]'
  await editor.setValue(args)
  await wrapper.get('.invoke-btn').trigger('click')
  await flushPromises()
  expect(JSON.parse(request.mock.lastCall![0].data)).toMatchObject({
    signature: 'User->void',
    args: JSON.parse(args)
  })
  expect(
    wrapper.get<HTMLTextAreaElement>('[data-editor="responseEditor-1"]').element.value
  ).toContain(reason)
})
