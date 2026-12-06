<!--
  ~ Licensed to the Apache Software Foundation (ASF) under one or more
  ~ contributor license agreements.  See the NOTICE file distributed with
  ~ this work for additional information regarding copyright ownership.
  ~ The ASF licenses this file to You under the Apache License, Version 2.0
  ~ (the "License"); you may not use this file except in compliance with
  ~ the License.  You may obtain a copy of the License at
  ~
  ~     http://www.apache.org/licenses/LICENSE-2.0
  ~
  ~ Unless required by applicable law or agreed to in writing, software
  ~ distributed under the License is distributed on an "AS IS" BASIS,
  ~ WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
  ~ See the License for the specific language governing permissions and
  ~ limitations under the License.
-->
<template>
  <div class="cluster-overview">
    <!-- Row 1: KPI Summary Cards -->
    <section class="kpi-grid" aria-label="Cluster summary">
      <button
        v-for="card in kpiCards"
        :key="card.key"
        type="button"
        class="kpi-card"
        @click="navigateTo(card.path)"
      >
        <div class="kpi-meta">
          <span class="kpi-label">{{ $t(card.labelKey) }}</span>
          <span class="kpi-value">{{ loading || card.value === null ? '—' : card.value }}</span>
        </div>
        <div class="kpi-icon-wrap" aria-hidden="true">
          <Icon :icon="card.icon" class="kpi-icon" />
        </div>
      </button>
    </section>

    <!-- Row 2: Distribution Charts -->
    <section class="charts-grid" aria-label="Cluster distributions">
      <article v-for="chart in chartConfigs" :key="chart.id" class="panel-card chart-card">
        <header class="panel-header">
          <h3 class="panel-title">{{ chart.title }}</h3>
          <span class="panel-badge">{{ chart.total }}</span>
        </header>

        <div class="chart-body">
          <div v-if="!loading && chart.items.length === 0" class="chart-empty">
            <a-empty :image="Empty.PRESENTED_IMAGE_SIMPLE" :description="$t('noData')" />
          </div>
          <template v-else>
            <div :id="chart.id" class="donut-canvas" />
            <ul class="chart-legend">
              <li v-for="(entry, idx) in chart.items" :key="entry.item" class="legend-row">
                <span class="legend-left">
                  <span
                    class="legend-dot"
                    :style="{ background: CHART_PALETTE[idx % CHART_PALETTE.length] }"
                  />
                  <span class="legend-name" :title="entry.item">{{ entry.item }}</span>
                </span>
                <span class="legend-right">
                  <span class="legend-count">{{ entry.count }}</span>
                  <span class="legend-pct">{{ (entry.percent * 100).toFixed(1) }}%</span>
                </span>
              </li>
            </ul>
          </template>
        </div>
      </article>
    </section>

    <!-- Row 3: Cluster Infrastructure Metadata -->
    <section class="panel-card infra-card" aria-label="Cluster infrastructure">
      <header class="panel-header">
        <h3 class="panel-title">{{ $t('overviewDomain.infraConfig') }}</h3>
      </header>

      <div class="infra-grid">
        <div v-for="entry in metadataEntries" :key="entry.key" class="infra-item">
          <span class="infra-key">{{ entry.key }}</span>
          <div class="infra-val-wrap">
            <span v-if="entry.displayValue" class="infra-val" :title="entry.displayValue">
              {{ entry.displayValue }}
            </span>
            <span v-else class="infra-empty">—</span>

            <div v-if="entry.displayValue" class="infra-actions">
              <a
                v-if="entry.isHttp"
                :href="entry.displayValue"
                target="_blank"
                rel="noopener noreferrer"
                class="icon-action"
                :title="$t('overviewDomain.openInNewTab')"
              >
                <ExportOutlined />
              </a>
              <button
                type="button"
                class="icon-action"
                :title="$t('copy')"
                @click="copyValue(entry.displayValue)"
              >
                <CopyOutlined />
              </button>
            </div>
          </div>
        </div>
      </div>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import useClipboard from 'vue-clipboard3'
import { Icon } from '@iconify/vue'
import { CopyOutlined, ExportOutlined } from '@ant-design/icons-vue'
import { Empty, message } from 'ant-design-vue'
import { Chart } from '@antv/g2'
import { PRIMARY_COLOR } from '@/base/constants'
import { getClusterInfo } from '@/api/service/clusterInfo'
import { getMetricsMetadata } from '@/api/service/serverInfo'

defineOptions({
  name: 'ClusterOverview'
})

interface DistributionItem {
  item: string
  count: number
  percent: number
}

const CHART_PALETTE = ['#17b393', '#3b82f6', '#0ea5e9', '#f59e0b', '#8b5cf6', '#94a3b8']

const router = useRouter()
const { t } = useI18n()
const { toClipboard } = useClipboard()
const primaryColor = PRIMARY_COLOR
const loading = ref(true)
const chartInstances: Chart[] = []
let isUnmounted = false

const counts = reactive<{
  appCount: number | null
  serviceCount: number | null
  insCount: number | null
}>({
  appCount: null,
  serviceCount: null,
  insCount: null
})

const distributions = reactive<{
  releases: DistributionItem[]
  protocols: DistributionItem[]
  discoveries: DistributionItem[]
}>({
  releases: [],
  protocols: [],
  discoveries: []
})

const metadataInfo = ref<Record<string, string>>({})

const kpiCards = computed(() => [
  {
    key: 'application',
    labelKey: 'application',
    value: counts.appCount,
    icon: 'cil:applications-settings',
    path: '/resources/applications/list'
  },
  {
    key: 'services',
    labelKey: 'services',
    value: counts.serviceCount,
    icon: 'carbon:microservices-1',
    path: '/resources/services/list'
  },
  {
    key: 'instances',
    labelKey: 'instances',
    value: counts.insCount,
    icon: 'ri:instance-line',
    path: '/resources/instances/list'
  }
])

const chartConfigs = computed(() => [
  {
    id: 'releases_container',
    title: t('overviewDomain.releaseDistribution'),
    items: distributions.releases,
    total: distributions.releases.reduce((sum, x) => sum + x.count, 0)
  },
  {
    id: 'protocols_container',
    title: t('overviewDomain.protocolDistribution'),
    items: distributions.protocols,
    total: distributions.protocols.reduce((sum, x) => sum + x.count, 0)
  },
  {
    id: 'discoveries_container',
    title: t('overviewDomain.discoveryDistribution'),
    items: distributions.discoveries,
    total: distributions.discoveries.reduce((sum, x) => sum + x.count, 0)
  }
])

const SENSITIVE_QUERY_KEYS =
  /password|passwd|pwd|secret|token|apikey|api_key|accesskey|access_key|secretkey|secret_key|auth/i

function sanitizeMetadataUrl(raw: string): string {
  if (!raw) return ''
  try {
    const parsed = new URL(raw)
    if (parsed.password) {
      parsed.username = ''
      parsed.password = ''
    }
    for (const key of Array.from(parsed.searchParams.keys())) {
      if (SENSITIVE_QUERY_KEYS.test(key)) {
        parsed.searchParams.delete(key)
      }
    }
    return parsed.toString()
  } catch {
    return raw
      .replace(/(\/\/)[^/@\s]+:[^/@\s]+@/g, '$1')
      .replace(
        /([?&](?:[^=&]*(?:password|passwd|pwd|secret|token|api_?key|access_?key|secret_?key|auth)[^=&]*)=)[^&]*/gi,
        '$1******'
      )
  }
}

const metadataEntries = computed(() =>
  Object.entries(metadataInfo.value || {}).map(([key, value]) => {
    const rawValue = typeof value === 'string' ? value.trim() : ''
    const displayValue = sanitizeMetadataUrl(rawValue)
    return {
      key,
      displayValue,
      isHttp: /^https?:\/\//i.test(displayValue)
    }
  })
)

function buildDistribution(source: Record<string, number> | undefined): DistributionItem[] {
  if (!source || typeof source !== 'object') {
    return []
  }
  const entries = Object.entries(source).filter(
    ([, count]) => typeof count === 'number' && count > 0
  )
  const total = entries.reduce((sum, [, count]) => sum + count, 0)
  if (total === 0) {
    return []
  }
  return entries
    .sort((a, b) => b[1] - a[1])
    .map(([item, count]) => ({
      item,
      count,
      percent: count / total
    }))
}

async function renderDonutChart(containerId: string, items: DistributionItem[], total: number) {
  if (items.length === 0) return
  const el = document.getElementById(containerId)
  if (!el) return

  const chart = new Chart({
    container: containerId,
    autoFit: true,
    height: 176,
    padding: 8
  })

  chart.coordinate({ type: 'theta', outerRadius: 0.88, innerRadius: 0.62 })

  chart
    .interval()
    .data(items)
    .transform({ type: 'stackY' })
    .encode('y', 'percent')
    .encode('color', 'item')
    .scale('color', { range: CHART_PALETTE })
    .legend(false)
    .tooltip((data: DistributionItem) => ({
      name: data.item,
      value: `${data.count} (${(data.percent * 100).toFixed(1)}%)`
    }))

  chart
    .text()
    .style('text', String(total))
    .style('x', '50%')
    .style('y', '50%')
    .style('fontSize', 22)
    .style('fontWeight', 600)
    .style('fill', '#1f2937')
    .style('textAlign', 'center')
    .style('textBaseline', 'middle')

  await chart.render()
  if (isUnmounted) {
    chart.destroy()
    return
  }
  chartInstances.push(chart)
}

function navigateTo(path: string) {
  router.push(path)
}

async function copyValue(value: string) {
  if (!value) return
  try {
    await toClipboard(value)
    message.success(t('copySuccessfully'))
  } catch {
    message.error(t('overviewDomain.copyFailed'))
  }
}

function destroyCharts() {
  while (chartInstances.length > 0) {
    chartInstances.pop()?.destroy()
  }
}

onMounted(async () => {
  loading.value = true
  try {
    const [clusterResult, metaResult] = await Promise.allSettled([
      getClusterInfo({}),
      getMetricsMetadata({})
    ])
    if (isUnmounted) return

    if (clusterResult.status === 'fulfilled') {
      const clusterData = clusterResult.value?.data || {}
      counts.appCount = clusterData.appCount ?? 0
      counts.serviceCount = clusterData.serviceCount ?? 0
      counts.insCount = clusterData.insCount ?? 0

      distributions.releases = buildDistribution(clusterData.releases)
      distributions.protocols = buildDistribution(clusterData.protocols)
      distributions.discoveries = buildDistribution(clusterData.discoveries)
    }

    if (metaResult.status === 'fulfilled') {
      metadataInfo.value = metaResult.value?.data || {}
    }
  } finally {
    if (!isUnmounted) {
      loading.value = false
    }
  }

  if (isUnmounted) return
  await nextTick()
  if (isUnmounted) return

  destroyCharts()
  for (const cfg of chartConfigs.value) {
    if (isUnmounted) return
    await renderDonutChart(cfg.id, cfg.items, cfg.total)
  }
})

onBeforeUnmount(() => {
  isUnmounted = true
  destroyCharts()
})
</script>

<style lang="less" scoped>
.cluster-overview {
  height: 100%;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 16px;
  padding-bottom: 16px;
}

.kpi-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 16px;
  flex-shrink: 0;
}

.kpi-card {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 20px 22px;
  background: #ffffff;
  border: 1px solid #eef0f4;
  border-radius: 10px;
  text-align: left;
  cursor: pointer;
  transition:
    border-color 0.15s ease,
    box-shadow 0.15s ease,
    transform 0.15s ease;

  &:hover {
    border-color: v-bind('primaryColor');
    box-shadow: 0 4px 12px rgba(15, 23, 42, 0.05);
    transform: translateY(-1px);
  }

  &:focus-visible {
    outline: 2px solid v-bind('primaryColor');
    outline-offset: 1px;
  }
}

.kpi-meta {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.kpi-label {
  font-size: 13px;
  font-weight: 500;
  color: #64748b;
}

.kpi-value {
  font-size: 28px;
  font-weight: 600;
  line-height: 1.2;
  color: #0f172a;
  font-variant-numeric: tabular-nums;
}

.kpi-icon-wrap {
  width: 44px;
  height: 44px;
  border-radius: 10px;
  background: color-mix(in srgb, v-bind('primaryColor') 12%, #ffffff);
  color: v-bind('primaryColor');
  display: flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
}

.kpi-icon {
  font-size: 24px;
}

.charts-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 16px;
  flex-shrink: 0;
}

.panel-card {
  background: #ffffff;
  border: 1px solid #eef0f4;
  border-radius: 10px;
  overflow: hidden;
  display: flex;
  flex-direction: column;
  flex-shrink: 0;
}

.panel-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 12px 18px;
  background: #fafbfc;
  border-bottom: 1px solid #eef0f4;
}

.panel-title {
  margin: 0;
  font-size: 14px;
  font-weight: 600;
  color: #1f2937;
}

.panel-badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 24px;
  height: 20px;
  padding: 0 7px;
  border-radius: 999px;
  background: #e2e8f0;
  color: #475569;
  font-size: 12px;
  font-weight: 500;
  font-variant-numeric: tabular-nums;
}

.chart-body {
  padding: 12px 18px 16px;
  display: flex;
  flex-direction: column;
  gap: 10px;
  flex: 1;
}

.chart-empty {
  padding: 36px 0;
}

.donut-canvas {
  width: 100%;
  height: 176px;
}

.chart-legend {
  list-style: none;
  margin: 0;
  padding: 8px 0 0;
  border-top: 1px solid #f1f5f9;
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.legend-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  font-size: 12.5px;
}

.legend-left {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.legend-dot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  flex-shrink: 0;
}

.legend-name {
  color: #334155;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.legend-right {
  display: inline-flex;
  align-items: center;
  gap: 10px;
  flex-shrink: 0;
  font-variant-numeric: tabular-nums;
}

.legend-count {
  color: #0f172a;
  font-weight: 600;
}

.legend-pct {
  color: #64748b;
  min-width: 44px;
  text-align: right;
}

.infra-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
}

.infra-item {
  display: grid;
  grid-template-columns: 112px minmax(0, 1fr);
  align-items: center;
  border-bottom: 1px solid #f1f5f9;
  border-right: 1px solid #f1f5f9;

  &:nth-child(2n) {
    border-right: none;
  }
}

.infra-key {
  padding: 12px 16px;
  background: #fafbfc;
  color: #475569;
  font-size: 13px;
  font-weight: 500;
  border-right: 1px solid #f1f5f9;
  height: 100%;
  display: flex;
  align-items: center;
}

.infra-val-wrap {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 10px 14px;
  min-width: 0;
}

.infra-val {
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 12.5px;
  color: #1f2937;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.infra-empty {
  color: #cbd5e1;
  font-size: 13px;
}

.infra-actions {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}

.icon-action {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 26px;
  height: 26px;
  border: none;
  border-radius: 5px;
  background: transparent;
  color: #64748b;
  cursor: pointer;
  transition:
    background-color 0.15s ease,
    color 0.15s ease;

  &:hover {
    background: #f1f5f9;
    color: v-bind('primaryColor');
  }
}

@media (max-width: 1024px) {
  .kpi-grid,
  .charts-grid,
  .infra-grid {
    grid-template-columns: 1fr;
  }

  .infra-item {
    border-right: none;
  }
}
</style>
