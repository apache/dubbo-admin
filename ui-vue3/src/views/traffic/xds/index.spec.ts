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
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import Antd, { message } from 'ant-design-vue'
import Services from './index.vue'

const api = vi.hoisted(() => ({
  listTargets: vi.fn(),
  listServices: vi.fn(),
  listBridges: vi.fn(),
  previewChange: vi.fn(),
  publishChange: vi.fn(),
  submitChange: vi.fn(),
  decideChange: vi.fn(),
  listBindings: vi.fn(),
  push: vi.fn(),
  mesh: { mesh: 'alpha' }
}))
vi.mock('@/api/service/platform', () => api)
vi.mock('@/stores/mesh', () => ({ useMeshStore: () => api.mesh }))
vi.mock('vue-router', () => ({ useRouter: () => ({ push: api.push }) }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key.split('.').pop() }) }))

const user = {
  id: 'alpha',
  namespace: 'apps',
  publish: true,
  rollback: true,
  traditional: 'alpha-traditional'
}
const service = {
  uid: 'service-one',
  application: 'stock',
  contracts: [],
  consumers: ['checkout'],
  binding: { name: 'stock', servicePort: 50051, source: { type: 'dual' } },
  instances: [
    { uid: 'one', pod: 'stock-1', version: 'v1', available: true, kubernetes: true, nacos: true }
  ],
  policy: {
    current: { number: 1, authority: 'kubernetes', policy: {}, digest: 'last' },
    status: { state: 'Written', observed: 1, digest: 'last' },
    history: [{ number: 0, policy: {}, authority: 'kubernetes' }]
  }
}
const proposal = {
  serviceUid: service.uid,
  current: service.policy.current,
  policy: {},
  digest: 'next',
  preview: { hostname: 'stock.apps', plans: [] }
}
async function page() {
  const wrapper = mount(Services, {
    attachTo: document.body,
    global: {
      plugins: [Antd],
      stubs: {
        Bindings: true,
        AModal: {
          props: ['open'],
          template: '<div v-if="open"><slot/><button @click="$emit(\'ok\')">confirm</button></div>'
        }
      }
    }
  })
  await flushPromises()
  const button = (text: string) => wrapper.findAll('button').find((b) => b.text() === text)!
  return { wrapper, button }
}
describe('managed service governance', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    vi.spyOn(message, 'success').mockImplementation(vi.fn())
    vi.spyOn(message, 'warning').mockImplementation(vi.fn())
    Object.defineProperty(window, 'matchMedia', {
      value: () => ({ matches: false, addListener: vi.fn(), removeListener: vi.fn() }),
      configurable: true
    })
    vi.stubGlobal(
      'ResizeObserver',
      class {
        observe() {}
        unobserve() {}
        disconnect() {}
      }
    )
    const style = window.getComputedStyle
    vi.spyOn(window, 'getComputedStyle').mockImplementation((el) => style(el))
    api.mesh.mesh = 'alpha'
    api.listTargets.mockResolvedValue({ data: [user] })
    api.listBridges.mockResolvedValue({ data: { sides: [] } })
    api.listServices.mockResolvedValue({ data: [service] })
    api.previewChange.mockResolvedValue({ data: proposal })
    api.publishChange.mockResolvedValue({ data: {} })
  })
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
    document.body.innerHTML = ''
  })
  it('shows the provider revision separately from consumer payload reads', async () => {
    const revision = '391fa766d3b4118fce61a86c03a37555'
    api.listServices.mockResolvedValue({
      data: [
        {
          ...service,
          instances: [{ ...service.instances[0], metadataRevision: revision }],
          coverage: {
            expected: 1,
            matched: 1,
            verified: 0,
            rejected: 0,
            observed: 0,
            clients: [
              {
                application: 'checkout',
                uid: 'client-id',
                pod: 'checkout-1',
                state: 'Matched',
                observed: new Date().toISOString(),
                report: {
                  resources: [],
                  destinations: [],
                  metadataReads: { confirmed: 4, center: 1, direct: 0 }
                }
              }
            ]
          }
        }
      ]
    })
    const { wrapper } = await page()
    expect(wrapper.get('code[title="' + revision + '"]').text()).toBe(revision.slice(0, 12))
    expect(wrapper.text()).toContain('metadataReads · 4 / 1 / 0')
    wrapper.unmount()
  })
  it('blocks new policy on unknown SDKs while keeping recovery available', async () => {
    api.listServices.mockResolvedValue({
      data: [
        {
          ...service,
          coverage: {
            expected: 1,
            matched: 0,
            verified: 0,
            rejected: 0,
            observed: 0,
            clients: [
              {
                application: 'checkout',
                uid: 'client-id',
                pod: 'checkout-1',
                state: 'Unknown',
                observed: new Date().toISOString()
              }
            ]
          }
        }
      ]
    })
    const { wrapper, button } = await page()
    expect(button('preview').attributes('disabled')).toBeDefined()
    expect(button('rollback').attributes('disabled')).toBeUndefined()
    expect(wrapper.text()).toContain('blockedBySDK')
    wrapper.unmount()
  })
  it('requires a preview and preserves the idempotency key after a lost response', async () => {
    const { wrapper, button } = await page()
    expect(button('preview').attributes('disabled')).toBeDefined()
    await wrapper.get('input[maxlength="160"]').setValue('source cutover')
    await button('preview').trigger('click')
    await flushPromises()
    expect(api.previewChange).toHaveBeenCalledWith(
      'alpha',
      'stock',
      expect.objectContaining({ authority: 'kubernetes', reason: 'source cutover', expected: 1 })
    )
    expect(api.publishChange).not.toHaveBeenCalled()
    api.publishChange.mockRejectedValueOnce(new Error('lost response'))
    await button('confirm').trigger('click')
    await flushPromises()
    await button('confirm').trigger('click')
    await flushPromises()
    expect(api.publishChange).toHaveBeenCalledTimes(2)
    expect(api.publishChange.mock.calls[0]).toEqual(api.publishChange.mock.calls[1])
    expect(api.publishChange.mock.calls[0][2]).toMatchObject({
      digest: 'next',
      requestId: expect.stringMatching(/^[a-f0-9]{32}$/)
    })
    wrapper.unmount()
  })
  it('previews rollback to zero and rejects a stale Service UID', async () => {
    api.previewChange.mockResolvedValue({ data: { ...proposal, serviceUid: 'different' } })
    const { wrapper, button } = await page()
    await button('rollback').trigger('click')
    await flushPromises()
    expect(api.previewChange.mock.calls[0][2]).toMatchObject({ rollback: 0, expected: 1 })
    expect(api.previewChange.mock.calls[0][2].policy).toBeUndefined()
    expect(message.warning).toHaveBeenCalledWith('stale')
    expect(button('confirm')).toBeUndefined()
    wrapper.unmount()
  })
  it('submits instead of directly publishing for a reviewed target', async () => {
    api.listTargets.mockResolvedValue({ data: [{ ...user, reviewRequired: true }] })
    const { wrapper, button } = await page()
    await wrapper.get('input[maxlength="160"]').setValue('production approval')
    await button('preview').trigger('click')
    await flushPromises()
    await button('confirm').trigger('click')
    await flushPromises()
    expect(api.publishChange).not.toHaveBeenCalled()
    expect(api.submitChange).toHaveBeenCalledWith(
      'alpha',
      'stock',
      expect.objectContaining({ digest: 'next', reason: 'production approval' })
    )
    wrapper.unmount()
  })
  it('binds a decision to its author and request', async () => {
    api.listTargets.mockResolvedValue({
      data: [{ ...user, subject: 'org:b', approve: true, publish: false, reviewRequired: true }]
    })
    const item = { id: '123', actor: 'org:a', state: 'Pending', request: { rollback: 0 } }
    api.listServices.mockResolvedValue({
      data: [{ ...service, policy: { ...service.policy, reviews: [item] } }]
    })
    const { wrapper, button } = await page()
    await wrapper.get('input[maxlength="300"]').setValue('reviewed')
    await button('acceptChange').trigger('click')
    await flushPromises()
    expect(api.decideChange).toHaveBeenCalledWith('alpha', 'stock', {
      id: '123',
      actor: 'org:a',
      reason: 'reviewed',
      rollback: true,
      approve: true
    })
    expect(api.publishChange).not.toHaveBeenCalled()
    wrapper.unmount()
  })
  it('shows expired imports separately from local service status', async () => {
    api.listBridges.mockResolvedValue({
      data: {
        peer: 'beta',
        sides: [
          {
            direction: 'import',
            state: 'Expired',
            items: [{ service: 'remote', revision: 7, gateway: '192.0.2.1:15443', routes: 5 }]
          }
        ]
      }
    })
    const { wrapper } = await page()
    expect(wrapper.text()).toContain('leaseExpired')
    expect(wrapper.text()).toContain('remote #7')
    expect(wrapper.text()).toContain('192.0.2.1:15443')
    wrapper.unmount()
  })
  it('switches the secondary authority to ZooKeeper without offering Nacos', async () => {
    const row = {
      ...service,
      binding: { ...service.binding, source: { type: 'dual-zookeeper' } },
      instances: [{ ...service.instances[0], nacos: false, zookeeper: true }]
    }
    api.listServices.mockResolvedValue({ data: [row] })
    const { wrapper, button } = await page()
    expect(wrapper.find('input[value="nacos"]').exists()).toBe(false)
    await wrapper.get('input[value="zookeeper"]').setValue(true)
    await wrapper.get('input[maxlength="160"]').setValue('switch')
    await button('preview').trigger('click')
    await flushPromises()
    expect(api.previewChange).toHaveBeenCalledWith(
      'alpha',
      'stock',
      expect.objectContaining({ authority: 'zookeeper' })
    )
    wrapper.unmount()
    api.listServices.mockResolvedValue({ data: [{ ...row, zookeeperUnavailable: true }] })
    const down = await page()
    expect(down.wrapper.get('input[value="zookeeper"]').attributes('disabled')).toBeDefined()
    expect(down.wrapper.get('input[value="union"]').attributes('disabled')).toBeDefined()
    expect(down.wrapper.get('input[value="kubernetes"]').attributes('disabled')).toBeUndefined()
    down.wrapper.unmount()
  })
  it('selects the ZooKeeper governor independently of Nacos', async () => {
    api.listTargets.mockResolvedValue({
      data: [{ ...user, traditional: '', zookeeper: 'alpha-zookeeper' }]
    })
    const { wrapper, button } = await page()
    expect(wrapper.text()).toContain('ZooKeeper')
    await button('routingRule').trigger('click')
    expect(api.mesh.mesh).toBe('alpha-zookeeper')
    wrapper.unmount()
  })
  it('keeps read-only targets isolated and selects the right governor', async () => {
    api.listTargets.mockResolvedValue({ data: [{ ...user, publish: false, rollback: false }] })
    const { wrapper, button } = await page()
    expect(button('preview').attributes('disabled')).toBeDefined()
    expect(button('rollback')).toBeUndefined()
    await button('routingRule').trigger('click')
    expect(api.mesh.mesh).toBe('alpha-traditional')
    expect(api.push).toHaveBeenCalledWith({ name: 'routingRuleIndex' })
    expect(api.publishChange).not.toHaveBeenCalled()
    wrapper.unmount()
  })
})
