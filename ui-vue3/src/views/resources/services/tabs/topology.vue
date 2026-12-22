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
  <div class="__container_app_topology">
    <section class="da-panel topology-panel">
      <header class="da-panel-header">
        <span class="topology-hint">{{ $t('topologyDomain.clickNodeHint') }}</span>
        <a-space :size="6">
          <a-button size="small" @click="zoomGraph(1.15)">{{
            $t('topologyDomain.zoomIn')
          }}</a-button>
          <a-button size="small" @click="zoomGraph(0.85)">{{
            $t('topologyDomain.zoomOut')
          }}</a-button>
          <a-button size="small" @click="fitGraph">{{ $t('topologyDomain.fitView') }}</a-button>
        </a-space>
      </header>
      <div class="topology-canvas-wrap">
        <!-- G6 mount point (service call topology) -->
        <div id="topology"></div>
      </div>
    </section>
    <!-- Right drawer: show service/application details after node click -->
    <a-drawer v-model:open="detailDrawerOpen" :title="detailTitle" placement="right" width="520">
      <a-spin :spinning="detailLoading">
        <a-typography-text v-if="detailError" type="danger">{{ detailError }}</a-typography-text>
        <a-empty
          v-else-if="!detailLoading && detailEntries.length === 0"
          :description="$t('topologyDomain.noDetailData')"
        />
        <a-descriptions
          v-else
          :column="1"
          size="small"
          bordered
          :labelStyle="{ fontWeight: '500', width: '132px', color: 'var(--da-text-secondary)' }"
        >
          <a-descriptions-item v-for="item in detailEntries" :key="item.key">
            <template #label>{{ formatFieldLabel(item.key) }}</template>
            <button
              v-if="item.key === 'appName' && item.value"
              type="button"
              class="da-entity-link da-mono"
              @click="goToAppDetail(String(item.value))"
            >
              {{ item.value }}
            </button>
            <button
              v-else-if="item.key === 'serviceName' && item.value"
              type="button"
              class="da-entity-link da-mono"
              @click="goToServiceDetail(currentDetailKey)"
            >
              {{ item.value }}
            </button>
            <div v-else-if="Array.isArray(item.value)" class="drawer-tag-list">
              <span
                v-for="(entry, idx) in item.value"
                :key="`${item.key}-${idx}`"
                class="da-meta-tag"
                :class="{ 'da-mono': isMonoField(item.key) }"
              >
                {{ formatValueForDisplay(entry) }}
              </span>
            </div>
            <span v-else :class="{ 'da-mono': isMonoField(item.key) }">
              {{ formatValueForDisplay(item.value) }}
            </span>
          </a-descriptions-item>
        </a-descriptions>
      </a-spin>
    </a-drawer>
  </div>
</template>

<script setup lang="tsx">
import { PRIMARY_COLOR } from '@/base/constants'
import { HTTP_STATUS } from '@/base/http/constants'
import { getServiceDetail, getServiceGraph } from '@/api/service/service'
import { getApplicationDetail } from '@/api/service/app'
import { computed, defineComponent, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import type { PropType } from 'vue'
import { VueNode } from 'g6-extension-vue'

import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ExtensionCategory, register, Graph, NodeEvent } from '@antv/g6'
import { ApiOutlined, CodeSandboxOutlined } from '@ant-design/icons-vue'
const route = useRoute()
const router = useRouter()
const { t, te } = useI18n()

// G6 graph instance for this view (resize/destroy lifecycle)
const graphRef = shallowRef<Graph | null>(null)
register(ExtensionCategory.NODE, 'vue-node', VueNode)

// Right-side detail drawer state
const detailDrawerOpen = ref(false)
const detailLoading = ref(false)
const detailError = ref('')
const detailData = shallowRef<Record<string, unknown>>({})

// Detail cache to avoid refetching the same node
const detailCache = new Map<string, Record<string, unknown>>()

// Current selected node info (for title and API selection)
const currentDetailKey = ref('')
const currentDetailType = ref('')
const selectedNodeId = ref('')
let detailRequestSeq = 0
let disposed = false

// Clear selection when the drawer closes to avoid stale highlight
const clearSelectedNode = () => {
  const id = selectedNodeId.value
  if (id && graphRef.value) {
    graphRef.value.setElementState(id, [])
  }
  selectedNodeId.value = ''
}

watch(detailDrawerOpen, (open) => {
  if (!open) {
    detailRequestSeq++
    detailLoading.value = false
    clearSelectedNode()
    currentDetailKey.value = ''
    currentDetailType.value = ''
  }
})

type VueNodeViewData = {
  id?: string | number
  label?: string
  type?: string
  rule?: unknown
  states?: string[]
  data?: Record<string, unknown>
}

const currentServiceName = computed(() => String(route.params?.pathId ?? ''))

const computeNodeWidth = (label: string) => {
  return Math.min(Math.max(label.length * 7.8 + 64, 140), 260)
}

const NODE_HEIGHT = 48

const isApplicationNode = (type: unknown) => {
  return String(type ?? '')
    .toLowerCase()
    .includes('application')
}

// Node renderer: choose icon by type and highlight for current/hover/selected state
const StatefulNode = defineComponent({
  props: {
    data: { type: Object as PropType<VueNodeViewData>, required: true }
  },
  setup(props) {
    const label = computed(() => {
      return String(props.data?.label ?? props.data?.id ?? '')
    })
    const type = computed(() => props.data?.type ?? 'application')
    const isApp = computed(() => isApplicationNode(type.value))
    const isCurrent = computed(
      () =>
        label.value === currentServiceName.value ||
        String(props.data?.id ?? '').startsWith(`${currentServiceName.value}:`)
    )
    const isSelected = computed(() => {
      const states = props.data?.states
      if (!Array.isArray(states)) return false
      return states.includes('selected') || states.includes('active')
    })
    const isDimmed = computed(() => {
      const states = props.data?.states
      if (!Array.isArray(states)) return false
      return states.includes('inactive') && !isSelected.value
    })

    return () => {
      const accent = PRIMARY_COLOR.value
      const borderColor = isSelected.value ? accent : isCurrent.value ? `${accent}88` : '#e2e8f0'
      const iconBg = isSelected.value || isCurrent.value ? `${accent}14` : '#f1f5f9'
      const iconColor = isSelected.value || isCurrent.value ? accent : '#475569'
      const shadow = isSelected.value
        ? `0 0 0 3px ${accent}24, 0 4px 12px rgba(15, 23, 42, 0.08)`
        : '0 1px 3px rgba(15, 23, 42, 0.06)'

      return (
        <div
          title={label.value}
          style={{
            display: 'flex',
            alignItems: 'center',
            gap: '10px',
            width: '100%',
            height: `${NODE_HEIGHT}px`,
            padding: '0 12px 0 10px',
            boxSizing: 'border-box',
            borderRadius: '10px',
            backgroundColor: '#ffffff',
            border: `1.5px solid ${borderColor}`,
            boxShadow: shadow,
            opacity: isDimmed.value ? 0.45 : 1,
            cursor: 'pointer',
            transition: 'border-color 0.15s ease, box-shadow 0.15s ease, opacity 0.15s ease'
          }}
        >
          <span
            style={{
              display: 'inline-flex',
              alignItems: 'center',
              justifyContent: 'center',
              width: '28px',
              height: '28px',
              borderRadius: '7px',
              backgroundColor: iconBg,
              color: iconColor,
              flexShrink: 0
            }}
          >
            {isApp.value ? (
              <CodeSandboxOutlined style={{ fontSize: '16px', lineHeight: 1 }} />
            ) : (
              <ApiOutlined style={{ fontSize: '16px', lineHeight: 1 }} />
            )}
          </span>
          <span
            style={{
              flex: 1,
              minWidth: 0,
              overflow: 'hidden',
              textOverflow: 'ellipsis',
              whiteSpace: 'nowrap',
              userSelect: 'none',
              fontSize: '12.5px',
              fontWeight: isCurrent.value || isSelected.value ? 600 : 500,
              fontFamily: 'var(--da-font-mono, ui-monospace, SFMono-Regular, Menlo, monospace)',
              color: '#0f172a',
              lineHeight: '18px'
            }}
          >
            {label.value}
          </span>
        </div>
      )
    }
  }
})

const detailTitle = computed(() => {
  const type = String(currentDetailType.value ?? '').toLowerCase()
  const base =
    type === 'application'
      ? t('topologyDomain.appDetailTitle')
      : t('topologyDomain.serviceDetailTitle')
  return currentDetailKey.value ? `${base}: ${currentDetailKey.value}` : base
})

const MONO_FIELDS = new Set([
  'appName',
  'serviceName',
  'dubboPorts',
  'dubboVersions',
  'images',
  'workloads',
  'rpcProtocols',
  'serialProtocols',
  'methods',
  'version',
  'group'
])

const isMonoField = (key: string) => MONO_FIELDS.has(key)

const formatFieldLabel = (key: string) => {
  const i18nKey = `topologyDomain.fields.${key}`
  return te(i18nKey) ? t(i18nKey) : key
}

const goToAppDetail = (appName: string) => {
  if (!appName) return
  detailDrawerOpen.value = false
  router.push({
    name: 'applicationDomain.detail',
    params: { pathId: appName }
  })
}

const goToServiceDetail = (serviceKey: string) => {
  if (!serviceKey) return
  const [serviceName = '', version = '', group = ''] = serviceKey.split(':')
  detailDrawerOpen.value = false
  router.push({
    name: 'distribution',
    params: { pathId: serviceName, group, version }
  })
}

// Expand detail object into description entries and filter empty values
const detailEntries = computed(() => {
  const data = detailData.value ?? {}
  const entries = Object.entries(data)
    .map(([key, value]) => {
      if (Array.isArray(value)) {
        const cleaned = value.map((item) => formatValueForDisplay(item).trim()).filter(Boolean)
        return { key, value: cleaned }
      }
      return { key, value }
    })
    .filter(({ value }) => {
      if (value === undefined || value === null) return false
      if (Array.isArray(value)) return value.length > 0
      return String(value).trim() !== ''
    })

  if (
    currentDetailType.value === 'service' &&
    currentDetailKey.value &&
    !entries.some((item) => item.key === 'serviceName')
  ) {
    const [serviceName = ''] = currentDetailKey.value.split(':')
    if (serviceName) {
      entries.unshift({ key: 'serviceName', value: serviceName })
    }
  }
  return entries
})

// Format values for display (primitives/arrays/objects)
const formatValueForDisplay = (v: unknown) => {
  if (v === null || v === undefined) return ''
  if (typeof v === 'string' || typeof v === 'number' || typeof v === 'boolean') return String(v)
  if (Array.isArray(v))
    return v
      .map((x) => formatValueForDisplay(x))
      .filter(Boolean)
      .join(', ')
  if (typeof v === 'object') {
    try {
      return JSON.stringify(v)
    } catch {
      return String(v)
    }
  }
  return String(v)
}

// Convert backend topology payload into G6 nodes/edges
const buildGraphData = (raw: any) => {
  const nodes = Array.isArray(raw?.nodes)
    ? raw.nodes.map((n: any) => ({
        id: String(n?.id ?? ''),
        label: n?.label ?? n?.id,
        type: n?.type,
        rule: n?.rule
      }))
    : []

  const edges = Array.isArray(raw?.edges)
    ? raw.edges.map((e: any, idx: number) => ({
        id: e?.id ?? `edge-${idx}`,
        source: String(e?.source ?? ''),
        target: String(e?.target ?? '')
      }))
    : []

  return { nodes, edges }
}

const buildEdgeOptions = (accent: string) => ({
  style: {
    stroke: '#94a3b8',
    endArrow: true,
    endArrowSize: 7,
    lineWidth: 1.4,
    strokeOpacity: 0.85
  },
  state: {
    active: {
      stroke: accent,
      lineWidth: 2,
      strokeOpacity: 1
    },
    selected: {
      stroke: accent,
      lineWidth: 2,
      strokeOpacity: 1
    },
    inactive: {
      stroke: '#cbd5e1',
      strokeOpacity: 0.35
    }
  }
})

// Render topology: create Graph, configure layout/styles/behaviors, bind node click
const renderTopology = (graphData: any) => {
  const root = document.getElementById('topology')
  if (!root) return

  graphRef.value?.destroy()
  graphRef.value = null

  const graph = new Graph({
    container: root,
    width: root.clientWidth || 800,
    height: Math.max(root.clientHeight || 500, 500),
    autoFit: 'view',
    padding: [48, 64, 56, 64],
    data: graphData,
    layout: {
      type: 'd3-force',
      link: { distance: 230, strength: 1 },
      collide: { radius: 85 }
    },
    node: {
      type: 'vue-node',
      style: {
        size: (d: any) => {
          const text = String(d?.label ?? d?.id ?? '')
          return [computeNodeWidth(text), NODE_HEIGHT]
        },
        dx: (d: any) => {
          const text = String(d?.label ?? d?.id ?? '')
          return -computeNodeWidth(text) / 2
        },
        dy: -NODE_HEIGHT / 2,
        component: (data) => <StatefulNode data={Object.assign({}, data)} />
      }
    },
    edge: buildEdgeOptions(PRIMARY_COLOR.value),
    behaviors: [
      'drag-canvas',
      'zoom-canvas',
      'click-select',
      {
        type: 'hover-activate',
        degree: 1,
        state: 'active',
        inactiveState: 'inactive'
      },
      { type: 'drag-element-force', fixed: true }
    ]
  })

  // On node click, choose detail API by node type and show it in the drawer
  const handleNodeClick = async (e: any) => {
    const serviceName = String(e?.target?.id ?? '')
    const nodeData: any = serviceName ? graphRef.value?.getNodeData(serviceName) : undefined

    if (!serviceName) return

    const seq = ++detailRequestSeq
    selectedNodeId.value = serviceName
    detailDrawerOpen.value = true
    currentDetailKey.value = serviceName
    currentDetailType.value = String(nodeData?.type ?? '')
      .toLowerCase()
      .includes('application')
      ? 'application'
      : 'service'
    detailError.value = ''

    // Return immediately on cache hit
    const cacheKey = `${serviceName}`
    const cached = detailCache.get(cacheKey)
    if (cached) {
      detailData.value = cached
      detailLoading.value = false
      return
    }

    detailData.value = {}
    detailLoading.value = true
    try {
      let res
      // application: use application detail API; service: split 'service:version:group' for service detail API
      if (nodeData.type === 'application') {
        res = await getApplicationDetail(nodeData.id)
      } else if (nodeData.type === 'service') {
        const splitParams = nodeData.id.split(':')
        res = await getServiceDetail({
          serviceName: splitParams[0],
          version: splitParams[1],
          group: splitParams[2]
        })
      }
      if (disposed || seq !== detailRequestSeq) return
      if (res?.code !== HTTP_STATUS.SUCCESS) {
        detailError.value = String(res?.message ?? t('topologyDomain.requestFailed'))
        detailData.value = {}
        return
      }

      const data = (res?.data ?? {}) as Record<string, unknown>
      detailCache.set(cacheKey, data)
      detailData.value = data
    } catch {
      if (disposed || seq !== detailRequestSeq) return
      detailError.value = t('topologyDomain.requestFailed')
      detailData.value = {}
    } finally {
      if (!disposed && seq === detailRequestSeq) {
        detailLoading.value = false
      }
    }
  }

  graph.on(NodeEvent.CLICK, handleNodeClick)

  graph.render()
  graphRef.value = graph
}

let resizeHandler: (() => void) | null = null
watch(detailEntries, () => {
  console.log('detailEntries', detailEntries.value)
})
onMounted(async () => {
  try {
    // Fetch service graph by route param and render with force layout
    const serviceName = String(route.params?.pathId ?? '')
    console.log('topology', serviceName)
    const res = await getServiceGraph(serviceName)
    if (res?.code !== HTTP_STATUS.SUCCESS) return
    const graphData = buildGraphData(res?.data)
    renderTopology(graphData)

    // Resize canvas on window resize (keep container width responsive)
    resizeHandler = () => {
      const root = document.getElementById('topology')
      if (!root || !graphRef.value) return
      graphRef.value.resize(root.clientWidth || 800, 500)
    }
    window.addEventListener('resize', resizeHandler)
  } catch {}
})

watch(PRIMARY_COLOR, (nextColor) => {
  if (!graphRef.value) return
  graphRef.value.setEdge(buildEdgeOptions(nextColor))
  graphRef.value.draw()
})

const zoomGraph = (ratio: number) => {
  graphRef.value?.zoomBy?.(ratio)
}

const fitGraph = () => {
  graphRef.value?.fitView?.()
}

onBeforeUnmount(() => {
  disposed = true
  detailRequestSeq++
  if (resizeHandler) window.removeEventListener('resize', resizeHandler)
  // Destroy Graph on unmount to release events/resources
  graphRef.value?.destroy()
  graphRef.value = null
})
</script>
<style lang="less" scoped>
.topology-panel {
  width: 100%;
}

.topology-hint {
  font-size: 12.5px;
  color: var(--da-text-muted);
}

.topology-canvas-wrap {
  width: 100%;
  background-color: var(--da-bg-surface);
  background-image: radial-gradient(rgba(148, 163, 184, 0.25) 1px, transparent 1px);
  background-size: 20px 20px;
}

#topology {
  width: 100%;
  min-height: 500px;
}

.drawer-tag-list {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
</style>
