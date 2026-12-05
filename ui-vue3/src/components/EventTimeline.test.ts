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

import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import EventTimeline from './EventTimeline.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string) => key
  })
}))

describe('EventTimeline', () => {
  it('allows loading more pages when client-side filter yields no matches and hasMore is true', async () => {
    const wrapper = mount(EventTimeline, {
      props: {
        events: [
          {
            time: '2026-12-06 07:00:00',
            type: 'normal',
            message: 'pod started',
            source: 'kubelet'
          }
        ],
        loading: false,
        loadingMore: false,
        hasMore: true
      },
      global: {
        mocks: { $t: (key: string) => key },
        stubs: {
          'a-empty': { template: '<div class="empty-stub"><slot /></div>' },
          'a-button': {
            emits: ['click'],
            template: '<button class="load-more-btn" @click="$emit(\'click\')"><slot /></button>'
          },
          'a-spin': { template: '<span />' }
        }
      }
    })

    // Click the "warning" filter pill (3rd pill)
    const pills = wrapper.findAll('.filter-pill')
    expect(pills[0].text()).toContain('1+')
    await pills[2].trigger('click')

    // Empty state should show an explicit Load More button
    const loadMoreBtn = wrapper.find('.event-empty .load-more-btn')
    expect(loadMoreBtn.exists()).toBe(true)

    await loadMoreBtn.trigger('click')
    expect(wrapper.emitted('loadMore')).toHaveLength(1)
  })
})
