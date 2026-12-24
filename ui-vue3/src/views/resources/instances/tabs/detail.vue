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
  <div class="__container_instance_detail">
    <div v-if="instanceMissing" class="da-panel missing-panel">
      <a-empty :description="$t('detailDomain.notFoundInstance')" />
    </div>

    <template v-else>
      <section class="da-panel">
        <div class="da-kv-grid">
          <div class="da-kv-item">
            <span class="da-kv-key">{{ $t('instanceDomain.registerState') }}</span>
            <div class="da-kv-val">
              <span
                class="da-status-badge"
                :class="registerBadgeClass(instanceDetail?.registerState)"
              >
                {{ instanceDetail?.registerState || '—' }}
              </span>
            </div>
          </div>

          <div class="da-kv-item">
            <span class="da-kv-key">{{ $t('instanceDomain.deployState') }}</span>
            <div class="da-kv-val">
              <span class="da-status-badge" :class="deployBadgeClass(instanceDetail?.deployState)">
                {{ instanceDetail?.deployState || '—' }}
              </span>
            </div>
          </div>

          <div class="da-kv-item">
            <span class="da-kv-key">{{ $t('instanceDomain.registerTime') }}</span>
            <div class="da-kv-val da-tabular">
              {{ formattedDate(instanceDetail?.registerTime) || '—' }}
            </div>
          </div>

          <div class="da-kv-item">
            <span class="da-kv-key">{{ $t('instanceDomain.startTime_k8s') }}</span>
            <div class="da-kv-val da-tabular">
              {{ formattedDate(instanceDetail?.startTime) || '—' }}
            </div>
          </div>
        </div>
      </section>

      <section class="da-panel">
        <header class="da-panel-header">
          <h3 class="da-panel-title">{{ $t('detailDomain.runtimeInfo') }}</h3>
        </header>
        <div class="da-kv-grid">
          <div class="da-kv-item">
            <span class="da-kv-key">{{ $t('instanceDomain.instanceIP') }}</span>
            <div class="da-kv-val">
              <span class="da-mono da-tabular">{{ instanceDetail?.ip || '—' }}</span>
              <button
                v-if="instanceDetail?.ip"
                type="button"
                class="da-icon-btn"
                :title="$t('copy')"
                @click="copyIt(instanceDetail.ip)"
              >
                <CopyOutlined />
              </button>
            </div>
          </div>

          <div class="da-kv-item">
            <span class="da-kv-key">{{ $t('instanceDomain.dubboPort') }}</span>
            <div class="da-kv-val">
              <span class="da-mono da-tabular">{{ instanceDetail?.rpcPort || '—' }}</span>
              <button
                v-if="instanceDetail?.rpcPort"
                type="button"
                class="da-icon-btn"
                :title="$t('copy')"
                @click="copyIt(String(instanceDetail.rpcPort))"
              >
                <CopyOutlined />
              </button>
            </div>
          </div>

          <div class="da-kv-item">
            <span class="da-kv-key">{{ $t('instanceDomain.whichApplication') }}</span>
            <div class="da-kv-val">
              <span
                v-if="instanceDetail?.appName"
                class="da-entity-link da-mono"
                @click="checkApplication(instanceDetail.appName)"
              >
                {{ instanceDetail.appName }}
              </span>
              <span v-else class="cell-empty">—</span>
            </div>
          </div>

          <div class="da-kv-item">
            <span class="da-kv-key">{{ $t('instanceDomain.deployCluster') }}</span>
            <div class="da-kv-val">
              <span v-if="instanceDetail?.deployCluster" class="da-meta-tag">{{
                instanceDetail.deployCluster
              }}</span>
              <span v-else class="cell-empty">—</span>
            </div>
          </div>

          <div class="da-kv-item">
            <span class="da-kv-key">{{ $t('instanceDomain.registerCluster') }}</span>
            <div class="da-kv-val val-left">
              <a-space v-if="instanceDetail?.registerClusters?.length" :size="6" wrap>
                <span
                  v-for="cluster in instanceDetail.registerClusters"
                  :key="cluster"
                  class="da-meta-tag"
                >
                  {{ cluster }}
                </span>
              </a-space>
              <span v-else class="cell-empty">—</span>
            </div>
          </div>

          <div class="da-kv-item">
            <span class="da-kv-key">{{ $t('instanceDomain.node') }}</span>
            <div class="da-kv-val">
              <span class="da-mono">{{ instanceDetail?.node || '—' }}</span>
              <button
                v-if="instanceDetail?.node"
                type="button"
                class="da-icon-btn"
                :title="$t('copy')"
                @click="copyIt(instanceDetail.node)"
              >
                <CopyOutlined />
              </button>
            </div>
          </div>

          <div class="da-kv-item">
            <span class="da-kv-key">{{ $t('instanceDomain.owningWorkload_k8s') }}</span>
            <div class="da-kv-val da-mono">{{ instanceDetail?.workloadName || '—' }}</div>
          </div>

          <div v-if="instanceDetail?.image" class="da-kv-item">
            <span class="da-kv-key">{{ $t('instanceDomain.instanceImage_k8s') }}</span>
            <div class="da-kv-val">
              <span class="da-mono">{{ instanceDetail.image }}</span>
              <button
                type="button"
                class="da-icon-btn"
                :title="$t('copy')"
                @click="copyIt(instanceDetail.image)"
              >
                <CopyOutlined />
              </button>
            </div>
          </div>

          <div
            v-if="instanceDetail?.labels && Object.keys(instanceDetail.labels).length > 0"
            class="da-kv-item is-full"
          >
            <span class="da-kv-key">{{ $t('instanceDomain.instanceLabel') }}</span>
            <div class="da-kv-val val-left">
              <div class="tag-list">
                <span
                  v-for="(value, key) in instanceDetail.labels"
                  :key="key"
                  class="da-meta-tag da-mono"
                >
                  {{ key }}={{ value }}
                </span>
              </div>
            </div>
          </div>
        </div>
      </section>

      <section v-if="instanceDetail?.probes" class="da-panel">
        <header class="da-panel-header">
          <h3 class="da-panel-title">{{ $t('detailDomain.healthProbes') }}</h3>
        </header>
        <div class="probe-grid">
          <div v-for="probe in probeRows" :key="probe.key" class="probe-card">
            <div class="probe-card-head">
              <span class="probe-name">{{ probe.label }}</span>
              <span class="da-status-badge" :class="probe.data?.open ? 'is-active' : 'is-inactive'">
                {{ probe.data?.open ? $t('detailDomain.enabled') : $t('detailDomain.disabled') }}
              </span>
            </div>
            <div v-if="probe.data?.type || probe.data?.port" class="probe-meta">
              <span v-if="probe.data?.type" class="da-meta-tag da-mono">
                {{ $t('detailDomain.probeType') }}: {{ probe.data.type }}
              </span>
              <span v-if="probe.data?.port" class="da-meta-tag da-mono da-tabular">
                {{ $t('detailDomain.probePort') }}: {{ probe.data.port }}
              </span>
            </div>
          </div>
        </div>
      </section>
    </template>
  </div>
</template>

<script lang="ts" setup>
import {
  computed,
  type ComponentInternalInstance,
  getCurrentInstance,
  onMounted,
  reactive,
  ref
} from 'vue'
import { CopyOutlined } from '@ant-design/icons-vue'
import { message } from 'ant-design-vue'
import { INSTANCE_DEPLOY_COLOR, INSTANCE_REGISTER_COLOR, statusBadgeClass } from '@/base/constants'
import { getInstanceDetail } from '@/api/service/instance'
import { useRoute, useRouter } from 'vue-router'
import { formattedDate } from '@/utils/DateUtil'
import { copyText } from '@/utils/clipboard'

const route = useRoute()
const router = useRouter()
const apiData: any = reactive({})
const {
  appContext: {
    config: { globalProperties }
  }
} = getCurrentInstance() as ComponentInternalInstance

const instanceDetail = reactive<any>({})
const instanceMissing = ref(false)

const probeRows = computed(() => [
  {
    key: 'startup',
    label: globalProperties.$t('detailDomain.startupProbe'),
    data: instanceDetail?.probes?.startupProbe
  },
  {
    key: 'readiness',
    label: globalProperties.$t('detailDomain.readinessProbe'),
    data: instanceDetail?.probes?.readinessProbe
  },
  {
    key: 'liveness',
    label: globalProperties.$t('detailDomain.livenessProbe'),
    data: instanceDetail?.probes?.livenessProbe
  }
])

onMounted(async () => {
  const { name, pathId } = route.params
  const params = {
    instanceName: name,
    instanceIP: pathId
  }
  try {
    apiData.detail = await getInstanceDetail(params, { silentError: true })
    Object.assign(instanceDetail, apiData.detail.data)
  } catch {
    instanceMissing.value = true
  }
})

const checkApplication = (appName: string) => {
  router.push({
    path: '/resources/applications/detail/' + appName
  })
}

async function copyIt(v: string) {
  try {
    await copyText(v)
    message.success(globalProperties.$t('messageDomain.success.copy'))
  } catch {
    message.error(globalProperties.$t('overviewDomain.copyFailed'))
  }
}

const registerBadgeClass = (state?: string) => {
  return statusBadgeClass(INSTANCE_REGISTER_COLOR[(state || 'UNREGISTERED').toUpperCase()])
}

const deployBadgeClass = (state?: string) => {
  return statusBadgeClass(INSTANCE_DEPLOY_COLOR[(state || 'UNKNOWN').toUpperCase()])
}
</script>

<style lang="less" scoped>
.__container_instance_detail {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.missing-panel {
  padding: 48px 20px;
}

.val-left {
  justify-content: flex-start;
}

.tag-list {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.probe-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 12px;
  padding: 14px 18px 16px;
}

.probe-card {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 12px 14px;
  border-radius: var(--da-radius-sm);
  background: var(--da-bg-subtle);
  border: 1px solid var(--da-border-subtle);
}

.probe-card-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.probe-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.probe-name {
  font-size: 13px;
  font-weight: 500;
  color: var(--da-text-default);
}

@media (max-width: 960px) {
  .probe-grid {
    grid-template-columns: 1fr;
  }
}
</style>
