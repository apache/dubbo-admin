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
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, nextTick } from 'vue'
import { message } from 'ant-design-vue'
import { HTTP_STATUS } from '@/base/http/constants'
import type { RuleVersion } from '@/api/service/traffic'
import type RuleHistoryDrawerType from './RuleHistoryDrawer.vue'
import type RuleHistoryPanelType from './RuleHistoryPanel.vue'

const mocks = vi.hoisted(() => {
  Object.defineProperty(globalThis, 'localStorage', {
    value: {
      getItem: () => null,
      setItem: () => undefined,
      removeItem: () => undefined
    },
    configurable: true
  })

  return {
    listRuleVersionsAPI: vi.fn(),
    rollbackRuleVersionAPI: vi.fn(),
    diffRuleVersionAPI: vi.fn()
  }
})

vi.mock('@/api/service/traffic', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/service/traffic')>()
  return {
    ...actual,
    listRuleVersionsAPI: mocks.listRuleVersionsAPI,
    rollbackRuleVersionAPI: mocks.rollbackRuleVersionAPI,
    diffRuleVersionAPI: mocks.diffRuleVersionAPI
  }
})

vi.mock('ant-design-vue', async (importOriginal) => {
  const actual = await importOriginal<typeof import('ant-design-vue')>()
  return {
    ...actual,
    message: {
      success: vi.fn(),
      warning: vi.fn(),
      error: vi.fn()
    }
  }
})

vi.mock('@/components/editor/MonacoEditor.vue', () => ({
  default: {
    name: 'MonacoEditor',
    template: '<div data-test="monaco-editor" />'
  }
}))

vi.mock('./RuleDiffEditor.vue', () => ({
  default: {
    name: 'RuleDiffEditor',
    template: '<div data-test="rule-diff-editor" />'
  }
}))

const version = (
  versionNo: number,
  isLatestRecorded: boolean,
  overrides: Partial<RuleVersion> = {}
): RuleVersion => ({
  ruleKind: 'ConditionRoute',
  mesh: '',
  resourceKey: '/demo-rule',
  ruleName: 'demo-rule',
  versionNo,
  contentHash: `hash-${versionNo}`,
  specJson: '{"key":"demo-rule"}',
  source: 'ADMIN',
  operation: 'UPDATE',
  author: 'admin',
  createdAt: '2026-06-19T00:00:00Z',
  isLatestRecorded,
  ...overrides
})

const drawerStub = defineComponent({
  props: ['items', 'error'],
  emits: ['rollback', 'diff-current', 'reload'],
  setup(props, { emit }) {
    return () =>
      h('div', { 'data-test': 'history-drawer' }, [
        props.error
          ? h('div', { 'data-test': 'history-error' }, [
              props.error,
              h(
                'button',
                { type: 'button', 'data-test': 'history-reload', onClick: () => emit('reload') },
                'reload'
              )
            ])
          : null,
        ...(props.items as RuleVersion[]).map((item) =>
          h('div', [
            h(
              'button',
              {
                type: 'button',
                'data-test': `diff-${item.versionNo}`,
                onClick: () => emit('diff-current', item)
              },
              `diff-${item.versionNo}`
            ),
            h(
              'button',
              {
                type: 'button',
                'data-test': `rollback-${item.versionNo}`,
                onClick: () => emit('rollback', item)
              },
              `rollback-${item.versionNo}`
            )
          ])
        )
      ])
  }
})

const modalStub = defineComponent({
  props: ['open', 'confirmLoading', 'closable', 'maskClosable', 'keyboard', 'cancelButtonProps'],
  emits: ['ok', 'update:open'],
  setup(props, { emit, slots }) {
    return () =>
      props.open
        ? h(
            'div',
            {
              'data-test': 'modal',
              'data-loading': String(Boolean(props.confirmLoading)),
              'data-closable': String(props.closable !== false),
              'data-mask-closable': String(props.maskClosable !== false),
              'data-keyboard': String(props.keyboard !== false),
              'data-cancel-disabled': String(Boolean(props.cancelButtonProps?.disabled))
            },
            [
              slots.default?.(),
              h(
                'button',
                { type: 'button', 'data-test': 'modal-ok', onClick: () => emit('ok') },
                'ok'
              ),
              h(
                'button',
                {
                  type: 'button',
                  'data-test': 'modal-close',
                  onClick: () => emit('update:open', false)
                },
                'close'
              )
            ]
          )
        : null
  }
})

const textAreaStub = defineComponent({
  emits: ['update:value'],
  setup(_props, { emit }) {
    return () =>
      h('textarea', {
        'data-test': 'rollback-reason',
        onInput: (event: Event) => {
          emit('update:value', (event.target as HTMLTextAreaElement).value)
        }
      })
  }
})

const mountPanel = (props: Partial<InstanceType<typeof RuleHistoryPanelType>['$props']> = {}) =>
  mount(RuleHistoryPanel, {
    props: {
      open: true,
      kind: 'condition-rule',
      ruleName: 'demo-rule',
      title: 'History',
      ...props
    },
    global: {
      plugins: [i18n],
      stubs: {
        RuleHistoryDrawer: drawerStub,
        MonacoEditor: true,
        RuleDiffEditor: true,
        AModal: modalStub,
        'a-modal': modalStub,
        AAlert: { template: '<div />' },
        'a-alert': { template: '<div />' },
        ATypographyText: { template: '<span><slot /></span>' },
        'a-typography-text': { template: '<span><slot /></span>' },
        ATooltip: { template: '<span><slot /></span>' },
        'a-tooltip': { template: '<span><slot /></span>' },
        AForm: { template: '<form><slot /></form>' },
        'a-form': { template: '<form><slot /></form>' },
        AFormItem: { template: '<label><slot /></label>' },
        'a-form-item': { template: '<label><slot /></label>' },
        ATextarea: textAreaStub,
        'a-textarea': textAreaStub
      }
    }
  })

let i18n: typeof import('@/base/i18n').i18n
let RuleHistoryDrawer: typeof RuleHistoryDrawerType
let RuleHistoryPanel: typeof RuleHistoryPanelType

beforeAll(async () => {
  i18n = (await import('@/base/i18n')).i18n
  RuleHistoryDrawer = (await import('./RuleHistoryDrawer.vue')).default
  RuleHistoryPanel = (await import('./RuleHistoryPanel.vue')).default
})

beforeEach(() => {
  mocks.listRuleVersionsAPI.mockReset()
  mocks.rollbackRuleVersionAPI.mockReset()
  mocks.diffRuleVersionAPI.mockReset()
  vi.mocked(message.error).mockClear()
  vi.mocked(message.success).mockClear()
  vi.mocked(message.warning).mockClear()
})

const mountDrawer = (items: RuleVersion[]) =>
  mount(RuleHistoryDrawer, {
    props: {
      open: true,
      title: 'History',
      items
    },
    global: {
      plugins: [i18n],
      stubs: {
        ADrawer: {
          props: ['open'],
          template: '<div v-if="open"><slot name="title" /><slot /></div>'
        },
        'a-drawer': {
          props: ['open'],
          template: '<div v-if="open"><slot name="title" /><slot /></div>'
        },
        ASpin: { template: '<div><slot /></div>' },
        'a-spin': { template: '<div><slot /></div>' },
        AEmpty: { template: '<div data-test="empty" />' },
        'a-empty': { template: '<div data-test="empty" />' },
        ASpace: { template: '<div><slot /></div>' },
        'a-space': { template: '<div><slot /></div>' },
        ATag: { template: '<span><slot /></span>' },
        'a-tag': { template: '<span><slot /></span>' },
        ATooltip: { template: '<div><slot /></div>' },
        'a-tooltip': { template: '<div><slot /></div>' },
        AButton: {
          props: {
            disabled: {
              type: Boolean,
              default: false
            }
          },
          emits: ['click'],
          template:
            '<button :disabled="disabled" @click="$emit(\'click\', $event)"><slot /></button>'
        },
        'a-button': {
          props: {
            disabled: {
              type: Boolean,
              default: false
            }
          },
          emits: ['click'],
          template:
            '<button :disabled="disabled" @click="$emit(\'click\', $event)"><slot /></button>'
        },
        ATypographyText: { template: '<span><slot /></span>' },
        'a-typography-text': { template: '<span><slot /></span>' }
      }
    }
  })

const rollbackButton = (wrapper: ReturnType<typeof mountDrawer>) => wrapper.findAll('button').at(-1)

describe('RuleHistoryPanel', () => {
  it('allows rollback for latest recorded non-delete versions', () => {
    const wrapper = mountDrawer([version(3, true)])

    rollbackButton(wrapper)?.trigger('click')

    expect(wrapper.emitted('rollback')?.[0][0]).toMatchObject({ versionNo: 3 })
  })

  it('disables rollback for delete markers', () => {
    const wrapper = mountDrawer([version(4, true, { operation: 'DELETE', specJson: '<deleted>' })])

    rollbackButton(wrapper)?.trigger('click')

    expect(wrapper.emitted('rollback')).toBeUndefined()
  })

  it('ignores stale history responses after ruleName changes', async () => {
    let resolveFirst: (value: unknown) => void = () => undefined
    mocks.listRuleVersionsAPI
      .mockReturnValueOnce(new Promise((resolve) => (resolveFirst = resolve)))
      .mockResolvedValueOnce({
        code: HTTP_STATUS.SUCCESS,
        data: {
          items: [version(7, true)],
          total: 1,
          latestRecordedVersionNo: 7,
          latestRecordedDeleted: false
        }
      })

    const wrapper = mountPanel({ ruleName: 'old-rule' })
    await wrapper.setProps({ ruleName: 'new-rule' })
    await flushPromises()

    resolveFirst({
      code: HTTP_STATUS.SUCCESS,
      data: {
        items: [version(3, true)],
        total: 1,
        latestRecordedVersionNo: 3,
        latestRecordedDeleted: false
      }
    })
    await flushPromises()

    expect(wrapper.emitted('latest-recorded-version-no-change')?.at(-1)).toEqual([7])
    expect(wrapper.text()).toContain('rollback-7')
    expect(wrapper.text()).not.toContain('rollback-3')
  })

  it('ignores stale rollback success after ruleName changes', async () => {
    mocks.listRuleVersionsAPI
      .mockResolvedValueOnce({
        code: HTTP_STATUS.SUCCESS,
        data: {
          items: [version(1, false)],
          total: 1,
          latestRecordedVersionNo: 2,
          latestRecordedDeleted: false
        }
      })
      .mockResolvedValueOnce({
        code: HTTP_STATUS.SUCCESS,
        data: {
          items: [version(3, false)],
          total: 1,
          latestRecordedVersionNo: 4,
          latestRecordedDeleted: false
        }
      })
    let resolveRollback: (value: unknown) => void = () => undefined
    mocks.rollbackRuleVersionAPI.mockReturnValueOnce(
      new Promise((resolve) => (resolveRollback = resolve))
    )

    const wrapper = mountPanel({ ruleName: 'old-rule' })
    await flushPromises()
    await wrapper.get('[data-test="rollback-1"]').trigger('click')
    await nextTick()
    await wrapper.get('[data-test="rollback-reason"]').setValue('restore old')
    await wrapper.get('[data-test="modal-ok"]').trigger('click')

    await wrapper.setProps({ ruleName: 'new-rule' })
    await flushPromises()
    await wrapper.get('[data-test="rollback-3"]').trigger('click')
    await nextTick()

    resolveRollback({
      code: HTTP_STATUS.SUCCESS,
      data: {
        rolledBackFromVersionNo: 1,
        versionNo: 5,
        source: 'ROLLBACK'
      }
    })
    await flushPromises()

    expect(wrapper.text()).toContain('rollback-3')
    expect(wrapper.find('[data-test="modal"]').exists()).toBe(true)
    expect(mocks.listRuleVersionsAPI).toHaveBeenCalledTimes(2)
  })

  it('shows backend rollback rejection errors', async () => {
    mocks.listRuleVersionsAPI.mockResolvedValue({
      code: HTTP_STATUS.SUCCESS,
      data: {
        items: [version(1, true)],
        total: 1,
        latestRecordedVersionNo: 1,
        latestRecordedDeleted: false
      }
    })
    mocks.rollbackRuleVersionAPI.mockRejectedValue({
      code: 'InvalidArgument',
      message: 'cannot roll back to a version identical to current'
    })

    const wrapper = mountPanel()
    await flushPromises()
    await wrapper.get('[data-test="rollback-1"]').trigger('click')
    await nextTick()
    await wrapper.get('[data-test="rollback-reason"]').setValue('same content')
    await wrapper.get('[data-test="modal-ok"]').trigger('click')
    await flushPromises()

    expect(message.error).toHaveBeenCalledWith('cannot roll back to a version identical to current')
  })

  it('disables Diff previous when viewing the earliest recorded version', async () => {
    mocks.listRuleVersionsAPI.mockResolvedValue({
      code: HTTP_STATUS.SUCCESS,
      data: {
        items: [version(2, true), version(1, false)],
        total: 2,
        latestRecordedVersionNo: 2,
        latestRecordedDeleted: false
      }
    })
    mocks.diffRuleVersionAPI.mockResolvedValue({
      code: HTTP_STATUS.SUCCESS,
      data: {
        left: { versionNo: 1, specJson: '{"enabled":false}' },
        right: { versionNo: 2, specJson: '{"enabled":true}' }
      }
    })

    const wrapper = mountPanel()
    await flushPromises()
    await wrapper.get('[data-test="diff-1"]').trigger('click')
    await flushPromises()

    const diffButtons = wrapper.findAll('.diff-pill')
    expect(diffButtons[1].attributes('disabled')).toBeDefined()
    await diffButtons[1].trigger('click')
    expect(mocks.diffRuleVersionAPI).toHaveBeenCalledTimes(1)
  })

  it('does not reopen closed diff modal and cancels in-flight previous switch when returning to current', async () => {
    mocks.listRuleVersionsAPI.mockResolvedValue({
      code: HTTP_STATUS.SUCCESS,
      data: {
        items: [version(2, true), version(1, false)],
        total: 2,
        latestRecordedVersionNo: 2,
        latestRecordedDeleted: false
      }
    })
    let resolvePrev1: (value: unknown) => void = () => undefined
    let resolvePrev2: (value: unknown) => void = () => undefined
    mocks.diffRuleVersionAPI
      .mockResolvedValueOnce({
        code: HTTP_STATUS.SUCCESS,
        data: {
          left: { versionNo: 2, specJson: '{"v":2}' },
          right: { versionNo: 2, specJson: '{"v":2}' }
        }
      })
      .mockReturnValueOnce(new Promise((resolve) => (resolvePrev1 = resolve)))
      .mockReturnValueOnce(new Promise((resolve) => (resolvePrev2 = resolve)))

    const wrapper = mountPanel()
    await flushPromises()
    await wrapper.get('[data-test="diff-2"]').trigger('click')
    await flushPromises()

    // Click Previous, then immediately click back to Current before Previous resolves.
    const diffButtons = wrapper.findAll('.diff-pill')
    expect(diffButtons[1].attributes('disabled')).toBeUndefined()
    await diffButtons[1].trigger('click')
    await diffButtons[0].trigger('click')

    resolvePrev1({
      code: HTTP_STATUS.SUCCESS,
      data: {
        left: { versionNo: 2, specJson: '{"v":2}' },
        right: { versionNo: 1, specJson: '{"v":1}' }
      }
    })
    await flushPromises()

    expect(wrapper.findAll('.diff-pill')[0].classes()).toContain('active')
    expect(wrapper.findAll('.diff-pill')[1].classes()).not.toContain('active')

    // Start Previous switch again, then close the modal before it resolves.
    await wrapper.findAll('.diff-pill')[1].trigger('click')
    await wrapper.get('[data-test="modal-close"]').trigger('click')
    await nextTick()
    expect(wrapper.find('[data-test="modal"]').exists()).toBe(false)

    resolvePrev2({
      code: HTTP_STATUS.SUCCESS,
      data: {
        left: { versionNo: 2, specJson: '{"v":2}' },
        right: { versionNo: 1, specJson: '{"v":1}' }
      }
    })
    await flushPromises()

    expect(wrapper.find('[data-test="modal"]').exists()).toBe(false)
  })

  it('ignores a late diff response that resolves after a rollback completes', async () => {
    mocks.listRuleVersionsAPI
      .mockResolvedValueOnce({
        code: HTTP_STATUS.SUCCESS,
        data: {
          items: [version(2, true), version(1, false)],
          total: 2,
          latestRecordedVersionNo: 2,
          latestRecordedDeleted: false
        }
      })
      .mockResolvedValueOnce({
        code: HTTP_STATUS.SUCCESS,
        data: {
          items: [version(3, true), version(2, false), version(1, false)],
          total: 3,
          latestRecordedVersionNo: 3,
          latestRecordedDeleted: false
        }
      })
    let resolveLateDiff: (value: unknown) => void = () => undefined
    mocks.diffRuleVersionAPI.mockReturnValueOnce(
      new Promise((resolve) => (resolveLateDiff = resolve))
    )
    mocks.rollbackRuleVersionAPI.mockResolvedValueOnce({
      code: HTTP_STATUS.SUCCESS,
      data: {
        rolledBackFromVersionNo: 1,
        versionNo: 3,
        source: 'ROLLBACK'
      }
    })

    const wrapper = mountPanel()
    await flushPromises()

    // Start diff-1 (remains pending), then roll back to v1 and finish rollback.
    await wrapper.get('[data-test="diff-1"]').trigger('click')
    await wrapper.get('[data-test="rollback-1"]').trigger('click')
    await nextTick()
    await wrapper.get('[data-test="rollback-reason"]').setValue('restore v1')
    await wrapper.get('[data-test="modal-ok"]').trigger('click')
    await flushPromises()

    expect(wrapper.emitted('rollback-success')).toEqual([[3]])
    expect(wrapper.find('[data-test="modal"]').exists()).toBe(false)

    // Late pre-rollback diff resolves after rollback finished; modal must stay closed.
    resolveLateDiff({
      code: HTTP_STATUS.SUCCESS,
      data: {
        left: { versionNo: 1, specJson: '{"v":1}' },
        right: { versionNo: 2, specJson: '{"v":2}' }
      }
    })
    await flushPromises()

    expect(wrapper.find('[data-test="modal"]').exists()).toBe(false)
  })

  it('locks rollback modal during submission and still completes same-rule rollback if drawer closes', async () => {
    mocks.listRuleVersionsAPI.mockResolvedValue({
      code: HTTP_STATUS.SUCCESS,
      data: {
        items: [version(2, true), version(1, false)],
        total: 2,
        latestRecordedVersionNo: 2,
        latestRecordedDeleted: false
      }
    })
    let resolveRollback: (value: unknown) => void = () => undefined
    mocks.rollbackRuleVersionAPI.mockReturnValueOnce(
      new Promise((resolve) => (resolveRollback = resolve))
    )

    const wrapper = mountPanel()
    await flushPromises()
    await wrapper.get('[data-test="rollback-1"]').trigger('click')
    await nextTick()
    await wrapper.get('[data-test="rollback-reason"]').setValue('restore v1')
    await wrapper.get('[data-test="modal-ok"]').trigger('click')
    await nextTick()

    const modal = wrapper.get('[data-test="modal"]')
    expect(modal.attributes('data-loading')).toBe('true')
    expect(modal.attributes('data-closable')).toBe('false')
    expect(modal.attributes('data-mask-closable')).toBe('false')
    expect(modal.attributes('data-keyboard')).toBe('false')
    expect(modal.attributes('data-cancel-disabled')).toBe('true')

    // Even if the drawer closes while the rollback write is in flight, completing
    // the write for the same rule must still emit rollback-success and release loading.
    await wrapper.setProps({ open: false })
    resolveRollback({
      code: HTTP_STATUS.SUCCESS,
      data: {
        rolledBackFromVersionNo: 1,
        versionNo: 3,
        source: 'ROLLBACK'
      }
    })
    await flushPromises()

    expect(wrapper.emitted('rollback-success')).toEqual([[3]])
    expect(wrapper.emitted('latest-recorded-version-no-change')?.at(-1)).toEqual([3])

    // Reopening the drawer and rollback modal must not be stuck in loading.
    await wrapper.setProps({ open: true })
    await flushPromises()
    await wrapper.get('[data-test="rollback-1"]').trigger('click')
    await nextTick()
    expect(wrapper.get('[data-test="modal"]').attributes('data-loading')).toBe('false')
  })

  it('reports history refresh failure separately after a successful rollback and allows history-only retry', async () => {
    mocks.listRuleVersionsAPI
      .mockResolvedValueOnce({
        code: HTTP_STATUS.SUCCESS,
        data: {
          items: [version(2, true), version(1, false)],
          total: 2,
          latestRecordedVersionNo: 2,
          latestRecordedDeleted: false
        }
      })
      .mockRejectedValueOnce(new Error('network down'))
      .mockResolvedValueOnce({
        code: HTTP_STATUS.SUCCESS,
        data: {
          items: [version(3, true), version(2, false), version(1, false)],
          total: 3,
          latestRecordedVersionNo: 3,
          latestRecordedDeleted: false
        }
      })
    mocks.rollbackRuleVersionAPI.mockResolvedValueOnce({
      code: HTTP_STATUS.SUCCESS,
      data: {
        rolledBackFromVersionNo: 1,
        versionNo: 3,
        source: 'ROLLBACK'
      }
    })

    const wrapper = mountPanel()
    await flushPromises()
    await wrapper.get('[data-test="rollback-1"]').trigger('click')
    await nextTick()
    await wrapper.get('[data-test="rollback-reason"]').setValue('restore v1')
    await wrapper.get('[data-test="modal-ok"]').trigger('click')
    await flushPromises()

    expect(message.success).toHaveBeenCalledTimes(1)
    expect(message.error).not.toHaveBeenCalled()
    expect(message.warning).toHaveBeenCalledTimes(1)
    expect(wrapper.emitted('rollback-success')).toEqual([[3]])
    expect(wrapper.emitted('latest-recorded-version-no-change')?.at(-1)).toEqual([3])
    expect(wrapper.find('[data-test="history-error"]').exists()).toBe(true)

    await wrapper.get('[data-test="history-reload"]').trigger('click')
    await flushPromises()

    expect(mocks.rollbackRuleVersionAPI).toHaveBeenCalledTimes(1)
    expect(mocks.listRuleVersionsAPI).toHaveBeenCalledTimes(3)
    expect(wrapper.find('[data-test="history-error"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('rollback-3')
  })

  it('clears stale latest highlight in RuleHistoryDrawer when rollback refresh fails and restores it on retry', async () => {
    mocks.listRuleVersionsAPI
      .mockResolvedValueOnce({
        code: HTTP_STATUS.SUCCESS,
        data: {
          items: [version(2, true), version(1, false)],
          total: 2,
          latestRecordedVersionNo: 2,
          latestRecordedDeleted: false
        }
      })
      .mockRejectedValueOnce(new Error('timeout'))
      .mockResolvedValueOnce({
        code: HTTP_STATUS.SUCCESS,
        data: {
          items: [version(3, true), version(2, false), version(1, false)],
          total: 3,
          latestRecordedVersionNo: 3,
          latestRecordedDeleted: false
        }
      })
    mocks.rollbackRuleVersionAPI.mockResolvedValueOnce({
      code: HTTP_STATUS.SUCCESS,
      data: {
        rolledBackFromVersionNo: 1,
        versionNo: 3,
        source: 'ROLLBACK'
      }
    })

    const alertStub = {
      props: ['message'],
      template: '<div data-test="drawer-alert">{{ message }}<slot name="action" /></div>'
    }
    const buttonStub = {
      props: { disabled: { type: Boolean, default: false } },
      emits: ['click'],
      template:
        '<button type="button" :disabled="disabled" @click="$emit(\'click\', $event)"><slot /></button>'
    }
    const wrapper = mount(RuleHistoryPanel, {
      props: {
        open: true,
        kind: 'condition-rule',
        ruleName: 'demo-rule',
        title: 'History'
      },
      global: {
        plugins: [i18n],
        stubs: {
          MonacoEditor: true,
          RuleDiffEditor: true,
          AModal: modalStub,
          'a-modal': modalStub,
          ADrawer: {
            props: ['open'],
            template: '<div v-if="open"><slot name="title" /><slot /></div>'
          },
          'a-drawer': {
            props: ['open'],
            template: '<div v-if="open"><slot name="title" /><slot /></div>'
          },
          AAlert: alertStub,
          'a-alert': alertStub,
          ASpin: { template: '<div><slot /></div>' },
          'a-spin': { template: '<div><slot /></div>' },
          AEmpty: { template: '<div />' },
          'a-empty': { template: '<div />' },
          ASpace: { template: '<div><slot /></div>' },
          'a-space': { template: '<div><slot /></div>' },
          ATag: { template: '<span class="drawer-badge-stub"><slot /></span>' },
          'a-tag': { template: '<span class="drawer-badge-stub"><slot /></span>' },
          ATypographyText: { template: '<span><slot /></span>' },
          'a-typography-text': { template: '<span><slot /></span>' },
          ATooltip: { template: '<span><slot /></span>' },
          'a-tooltip': { template: '<span><slot /></span>' },
          AButton: buttonStub,
          'a-button': buttonStub,
          AForm: { template: '<form><slot /></form>' },
          'a-form': { template: '<form><slot /></form>' },
          AFormItem: { template: '<label><slot /></label>' },
          'a-form-item': { template: '<label><slot /></label>' },
          ATextarea: textAreaStub,
          'a-textarea': textAreaStub
        }
      }
    })
    await flushPromises()

    expect(wrapper.findAll('.history-item.current')).toHaveLength(1)
    expect(wrapper.find('.history-item.current .version-pill').text()).toBe('v2')

    // Roll back to v1 -> backend creates v3, then history refresh times out.
    const v1RollbackBtn = wrapper.findAll('.history-item')[1].findAll('button').at(-1)
    await v1RollbackBtn?.trigger('click')
    await nextTick()
    await wrapper.get('[data-test="rollback-reason"]').setValue('restore v1')
    await wrapper.get('[data-test="modal-ok"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('.drawer-badge-stub').text()).toContain('v3')
    expect(wrapper.findAll('.history-item.current')).toHaveLength(0)
    expect(wrapper.findAll('.history-item .da-status-badge')).toHaveLength(0)

    // Click reload inside the alert -> v3 loads and becomes the sole highlighted item.
    await wrapper.get('[data-test="drawer-alert"] button').trigger('click')
    await flushPromises()

    expect(wrapper.findAll('.history-item.current')).toHaveLength(1)
    expect(wrapper.find('.history-item.current .version-pill').text()).toBe('v3')
    expect(wrapper.findAll('.history-item .da-status-badge')).toHaveLength(1)
  })
})
