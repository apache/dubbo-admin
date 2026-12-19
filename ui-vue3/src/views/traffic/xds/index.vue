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
  <section class="managed">
    <header>
      <h2>{{ t('managedServices') }}</h2>
      <a-space>
        <a-select
          v-model:value="targetId"
          :placeholder="label('target')"
          style="min-width: 245px"
          :disabled="busy"
          @change="changeTarget"
        >
          <a-select-option v-for="entry in targets" :key="entry.id" :value="entry.id"
            >{{ entry.id }} / {{ entry.namespace }}</a-select-option
          >
        </a-select>
        <a-button @click="refresh" :loading="loading" :disabled="busy">{{
          label('refresh')
        }}</a-button>
      </a-space>
    </header>
    <a-alert v-if="failed" type="error" show-icon :message="label('errors')" />
    <a-card size="small" v-if="access" class="capabilities">
      <strong>{{ label('capabilities') }}</strong>
      <p><a-tag color="blue">Triple · xDS</a-tag>{{ label('nativeRules') }}</p>
      <p class="muted">{{ label('excluded') }}</p>
      <template v-for="catalog in catalogs" :key="catalog.id">
        <p>
          <a-tag color="gold">{{ catalog.type }} · {{ catalog.id }}</a-tag
          >{{ label('traditionalRules') }}
        </p>
        <a-space wrap>
          <a-button
            v-for="rule in traditionalRules"
            :key="rule"
            size="small"
            :disabled="busy"
            @click="openTraditional(rule, catalog.id)"
            >{{ t(rule) }}</a-button
          >
        </a-space>
      </template>
    </a-card>
    <a-card
      v-if="bridge?.peer"
      size="small"
      class="capabilities"
      :title="label('bridge') + ' · ' + targetId + ' ↔ ' + bridge.peer"
    >
      <p class="muted">{{ label('bridgeScope') }}</p>
      <section v-for="side in bridge.sides" :key="side.direction" class="receipt">
        <strong>{{ label('bridge' + side.direction) }}</strong>
        <a-tag :color="side.state === 'Current' ? 'blue' : 'orange'">{{
          label('lease' + side.state)
        }}</a-tag>
        <span v-if="side.expires"
          >{{ label('expiresAt') }} · {{ new Date(side.expires).toLocaleString() }}</span
        >
        <p v-for="item in side.items" :key="item.service">
          <code>{{ item.service }} #{{ item.revision }}</code> · {{ item.gateway }} ·
          {{ label('gatewayRoutes') }} {{ item.routes }} · {{ item.routeName }}
          <span v-if="item.clients">
            <br />
            {{ label('gatewayClients') }} {{ item.clients.matched }}/{{ item.clients.expected }} ·
            {{ label('gatewayRejected') }} {{ item.clients.rejected }} ·
            {{ label('gatewaySuccess') }} {{ item.clients.withSuccess }} ·
            {{ label('gatewayErrors') }} {{ item.clients.withErrors }}
          </span>
        </p>
      </section>
    </a-card>
    <a-alert v-if="bridgeFailed" type="warning" :message="label('noBridgeStatus')" />
    <Bindings
      v-if="targetId"
      :key="targetId"
      :id="targetId"
      :can-bind="!!access?.bind"
      :version="refreshCount"
      @changed="refresh"
    />
    <a-spin :spinning="loading">
      <a-empty
        v-if="!loading && !failed && !current"
        :description="label(targets.length ? 'noServices' : 'empty')"
      />
      <div v-if="current" class="workspace">
        <aside>
          <h3>{{ label('services') }} · {{ services.length }}</h3>
          <button
            v-for="row in services"
            :key="row.uid"
            :class="{ active: row.uid === current.uid }"
            :disabled="busy"
            @click="select(row)"
          >
            <strong>{{ row.binding.name }}</strong>
            <span
              >{{ row.binding.source.type }} ·
              {{ row.instances.filter((item) => item.available).length }} /
              {{ row.instances.length }}</span
            >
          </button>
        </aside>
        <div class="content">
          <a-card
            :title="
              current.application + ' · ' + current.binding.name + ':' + current.binding.servicePort
            "
          >
            <template #extra
              ><a-tag color="blue">{{ current.binding.source.type }}</a-tag
              ><a-tag v-if="!canWrite">{{ label('readOnly') }}</a-tag></template
            >
            <a-alert
              v-if="registryDown"
              type="warning"
              :message="label('registryDown')"
              show-icon
            />
            <a-alert v-if="current.error" type="error" :message="current.error" show-icon />
            <div class="summary">
              <strong>{{ label('interface') }}</strong>
              <div v-for="c in current.contracts" :key="JSON.stringify(c)">
                <code>{{ c.interface }}</code> · {{ c.group || '—' }} / {{ c.version || '—' }} ·
                {{ c.protocol }}
              </div>
              <strong>{{ label('consumers') }}</strong>
              <div>{{ current.consumers.join(', ') || '—' }}</div>
            </div>
            <a-table
              :data-source="current.instances"
              row-key="uid"
              :pagination="false"
              size="small"
              :scroll="{ x: 620 }"
            >
              <a-table-column key="pod" title="Pod" data-index="pod" />
              <a-table-column
                v-if="secondary || current.binding.source.type === 'zookeeper'"
                key="sources"
                :title="label('source')"
              >
                <template #default="{ record }">
                  <a-tag v-if="record.kubernetes">Kubernetes</a-tag>
                  <a-tag v-if="record.nacos">Nacos</a-tag>
                  <a-tag v-if="record.zookeeper">ZooKeeper</a-tag>
                  <span v-if="!record.kubernetes && !record.nacos && !record.zookeeper">—</span>
                </template>
              </a-table-column>
              <a-table-column key="sdkVersion" title="SDK" data-index="sdkVersion" />
              <a-table-column key="metadataRevision" :title="label('metadataRevision')">
                <template #default="{ record }">
                  <code :title="record.metadataRevision">{{
                    record.metadataRevision?.slice(0, 12) || '—'
                  }}</code>
                </template>
              </a-table-column>
              <a-table-column key="ip" title="IP" data-index="ip" />
              <a-table-column key="served" :title="label('served')"
                ><template #default="{ record }">{{
                  stats(record.served)
                }}</template></a-table-column
              >
              <a-table-column key="version" :title="label('version')" data-index="version" />
              <a-table-column
                v-for="field in ['registered', 'ready', 'available']"
                :key="field"
                :title="label(field)"
              >
                <template #default="{ record }"
                  ><a-tag :color="record[field] ? 'green' : 'default'">{{
                    label(record[field] ? 'yes' : 'no')
                  }}</a-tag></template
                >
              </a-table-column>
            </a-table>
          </a-card>
          <a-card :title="label('coverage')">
            <template #extra v-if="current.coverage?.expected">
              <a-space>
                <a-tag color="blue"
                  >{{ label('Matched') }} {{ current.coverage.matched }} /
                  {{ current.coverage.expected }}</a-tag
                >
                <a-tag
                  v-if="current.policy.current.number"
                  :color="current.coverage.observed ? 'blue' : 'default'"
                  >{{
                    current.coverage.observed
                      ? label('activeCallers') + ' ' + current.coverage.observed
                      : label('noTraffic')
                  }}</a-tag
                >
                <a-tag
                  v-if="current.policy.current.number"
                  :color="
                    current.coverage.verified === current.coverage.expected ? 'green' : 'default'
                  "
                >
                  {{ label('hitCoverage') }} {{ current.coverage.verified ?? 0 }} /
                  {{ current.coverage.expected }}
                </a-tag>
                <a-tag v-if="current.coverage.rejected" color="red"
                  >{{ label('Rejected') }} {{ current.coverage.rejected }}</a-tag
                >
              </a-space>
            </template>
            <p class="muted" v-if="!current.coverage?.expected">{{ label('noEvidence') }}</p>
            <template v-else>
              <p class="muted">{{ label('scope') }} {{ label('hitScope') }}</p>
              <details v-for="client in current.coverage.clients" :key="client.uid" class="receipt">
                <summary>
                  {{ client.application }} · {{ client.pod }} · SDK {{ client.sdkVersion || '—' }}
                  <a-tag
                    v-if="!client.sdkVersion?.trim() || client.capabilities !== 'triple-v1'"
                    color="orange"
                    >{{ label('unknownSDK') }}</a-tag
                  >
                  <a-tag
                    :color="
                      client.state === 'Matched'
                        ? 'green'
                        : client.state === 'Rejected'
                          ? 'red'
                          : 'default'
                    "
                    >{{ label(client.state) }}</a-tag
                  >
                  {{ new Date(client.observed).toLocaleString() }}
                </summary>
                <div v-for="hit in client.hits" :key="hit.cluster">
                  <a-tag
                    :color="
                      hit.state === 'Confirmed'
                        ? 'green'
                        : hit.state === 'WrongVersion' || hit.state === 'Errors'
                          ? 'red'
                          : 'default'
                    "
                    >{{ label('hit' + hit.state) }}</a-tag
                  >
                  <code>{{ hit.cluster }}</code> {{ hit.pod }} {{ hit.version }}
                </div>
                <template v-if="client.report">
                  <p>
                    {{ client.report.target }} · {{ client.report.connection }} ·
                    {{ label('available') }} {{ client.report.available }} · {{ label('timeout') }}
                    {{ client.report.timeoutMillis }} · {{ client.report.route || '—' }}
                  </p>
                  <p v-if="client.report.metadataReads">
                    {{ label('metadataReads') }} · {{ client.report.metadataReads.confirmed }} /
                    {{ client.report.metadataReads.center }} /
                    {{ client.report.metadataReads.direct }}
                  </p>
                  <a-table
                    :data-source="client.report.destinations || []"
                    row-key="cluster"
                    :pagination="false"
                    size="small"
                    :scroll="{ x: 750 }"
                  >
                    <a-table-column key="cluster" title="CDS" data-index="cluster" />
                    <a-table-column key="logical" :title="label('logical')"
                      ><template #default="{ record }">{{
                        stats(record.logical)
                      }}</template></a-table-column
                    >
                    <a-table-column key="ratio" :title="label('share')"
                      ><template #default="{ record }">{{
                        share(client.report, record.logical)
                      }}</template></a-table-column
                    >
                    <a-table-column
                      key="weight"
                      :title="label('effectiveWeight')"
                      data-index="weight"
                    />
                    <a-table-column
                      key="maxRequests"
                      :title="label('limit')"
                      data-index="maxRequests"
                    />
                    <a-table-column
                      key="successful"
                      :title="label('successes')"
                      data-index="successful"
                    />
                    <a-table-column key="errors" :title="label('failures')" data-index="errors" />
                  </a-table>
                  <p v-for="res in client.report.resources" :key="res.kind + res.name">
                    <a-tag>{{ res.kind }}</a-tag
                    >{{ res.name }} · {{ res.status }} · {{ res.version || '—' }}
                    <span v-if="res.acceptedAt">
                      · {{ new Date(res.acceptedAt).toLocaleString() }}</span
                    >
                  </p>
                </template>
              </details>
            </template>
          </a-card>
          <a-card :title="label('rules')">
            <template #extra>
              <a-space
                >{{ label('current') }} #{{ current.policy.current.number }}
                <a-tag
                  v-if="current.policy.current.number"
                  :color="status === 'written' ? 'green' : status === 'failed' ? 'red' : 'orange'"
                  >{{ label(status) }}</a-tag
                >
              </a-space>
            </template>
            <a-alert
              v-if="status === 'failed'"
              type="error"
              :message="current.policy.status.detail"
            />

            <details
              v-if="status === 'written' && current.policy.status.resources?.length"
              class="receipt"
            >
              <summary>{{ label('receipts') }}</summary>
              <p v-for="item in current.policy.status.resources" :key="item.uid">
                <b>{{ item.kind }} / {{ item.name }}</b
                ><br />UID {{ item.uid }} · RV {{ item.resourceVersion }}<br />
                <code>SHA-256 {{ item.digest }}</code>
              </p>
            </details>
            <a-alert v-if="unconfirmedClients" type="warning" :message="label('blockedBySDK')" />
            <a-form layout="vertical" :disabled="busy || !canWrite || !!current.error">
              <a-form-item v-if="secondary" :label="label('authority')" :help="label('migration')">
                <a-radio-group v-model:value="authority">
                  <a-radio-button value="kubernetes">Kubernetes</a-radio-button>
                  <a-radio-button :value="secondary" :disabled="registryDown">{{
                    secondary === 'zookeeper' ? 'ZooKeeper' : 'Nacos'
                  }}</a-radio-button>
                  <a-radio-button value="union" :disabled="registryDown">{{
                    label('union')
                  }}</a-radio-button>
                </a-radio-group>
              </a-form-item>
              <a-space wrap>
                <a-form-item :label="label('timeout')"
                  ><a-input-number
                    data-testid="xds-timeout"
                    v-model:value="draft.timeoutMillis"
                    :min="0"
                    :max="86400000"
                    :precision="0"
                /></a-form-item>
                <a-form-item :label="label('limit')"
                  ><a-input-number
                    v-model:value="draft.maxRequests"
                    :min="0"
                    :max="2147483647"
                    :precision="0"
                /></a-form-item>
              </a-space>
              <p class="muted">{{ label('defaults') }}</p>
              <div v-for="(subset, index) in draft.subsets" :key="index" class="subset">
                <a-input v-model:value="subset.name" :placeholder="label('subset')" />
                <a-select
                  v-model:value="subset.labels.version"
                  :placeholder="label('version')"
                  :options="versions"
                />
                <a-input-number
                  :data-testid="'xds-weight-' + index"
                  v-model:value="subset.weight"
                  :min="0"
                  :max="100"
                  :precision="0"
                  addon-after="%"
                />
                <a-button type="link" danger @click="draft.subsets.splice(index, 1)">{{
                  label('remove')
                }}</a-button>
              </div>
              <a-space class="actions">
                <a-button
                  :disabled="
                    !canWrite || busy || !!current.error || draft.subsets.length >= versions.length
                  "
                  data-testid="xds-add-version"
                  @click="addVersion"
                  >{{ label('add') }}</a-button
                >
                <a-tag v-if="draft.subsets.length" :color="sum === 100 ? 'green' : 'orange'"
                  >{{ label('weight') }} {{ sum }}%</a-tag
                >
              </a-space>
              <a-form-item :label="label('reason')"
                ><a-input data-testid="xds-reason" v-model:value="reason" :maxlength="160"
              /></a-form-item>
              <a-button
                type="primary"
                :loading="busy"
                :disabled="
                  !canWrite || !!current.error || pendingReview || !valid || !reason.trim()
                "
                data-testid="xds-preview"
                @click="preview()"
                >{{ label('preview') }}</a-button
              >
            </a-form>
          </a-card>
          <a-card v-if="access?.reviewRequired || reviews.length" :title="label('reviews')">
            <a-alert v-if="access?.reviewRequired" type="info" :message="label('needsReview')" />
            <div class="receipt" v-for="item in reviews" :key="item.id">
              <a-tag>{{ label('review' + item.state) }}</a-tag>
              {{ item.actor }} · {{ new Date(item.submitted).toLocaleString() }} ·
              {{ item.request.reason }}
              <details>
                <summary>{{ label('preview') }}</summary>
                <pre>{{ JSON.stringify(item.request, null, 2) }}</pre>
              </details>
              <template v-if="item.state === 'Pending'">
                <p>{{ label('expiresAt') }} · {{ new Date(item.expires).toLocaleString() }}</p>
                <a-space v-if="access?.approve && access.subject !== item.actor">
                  <a-input
                    v-model:value="decisionReason"
                    :maxlength="300"
                    :placeholder="label('decisionReason')"
                  />
                  <a-button
                    :disabled="busy || !decisionReason.trim()"
                    type="primary"
                    @click="decide(item, true)"
                    >{{ label('acceptChange') }}</a-button
                  >
                  <a-button
                    :disabled="busy || !decisionReason.trim()"
                    danger
                    @click="decide(item, false)"
                    >{{ label('declineChange') }}</a-button
                  >
                </a-space>
              </template>
              <p v-if="item.decision">
                {{ item.decision.reviewer }} · {{ item.decision.reason }} ·
                {{ item.decided ? new Date(item.decided).toLocaleString() : '' }}
              </p>
            </div>
          </a-card>
          <a-card :title="label('history')">
            <a-table
              :data-source="history"
              row-key="number"
              :pagination="{ pageSize: 6 }"
              size="small"
            >
              <a-table-column key="number" :title="label('revision')" data-index="number" />
              <a-table-column
                v-if="secondary"
                key="authority"
                :title="label('authority')"
                data-index="authority"
              />
              <a-table-column key="actor" :title="label('operator')" data-index="actor" />
              <a-table-column
                v-if="reviews.length"
                key="approvedBy"
                :title="label('reviewBy')"
                data-index="approvedBy"
              />
              <a-table-column key="reason" :title="label('reason')" data-index="reason" />
              <a-table-column key="created" :title="label('time')">
                <template #default="{ record }">{{
                  record.number ? new Date(record.created).toLocaleString() : '—'
                }}</template>
              </a-table-column>
              <a-table-column key="rollback">
                <template #default="{ record }">
                  <a-button
                    v-if="access?.rollback && record.number !== current.policy.current.number"
                    type="link"
                    :disabled="busy || !!current.error || pendingReview"
                    :data-testid="'xds-rollback-' + record.number"
                    @click="preview(record.number)"
                    >{{ label('rollback') }}</a-button
                  >
                </template>
              </a-table-column>
            </a-table>
          </a-card>
        </div>
      </div>
    </a-spin>
    <a-modal
      :open="!!review"
      :title="label('preview')"
      :ok-text="label(access?.reviewRequired ? 'submitForReview' : 'publish')"
      :confirm-loading="busy"
      :mask-closable="false"
      width="810px"
      @ok="publish"
      @cancel="review = undefined"
    >
      <template v-if="review">
        <h3>{{ review.id }} / {{ review.proposal.preview.hostname }}</h3>
        <p>{{ review.request.reason }}</p>
        <p>{{ label('consumers') }} · {{ current?.consumers.join(', ') || '—' }}</p>
        <a-alert v-if="catalogs.length" type="info" :message="label('onlyManaged')" />
        <p v-if="review.proposal.gateway">
          {{ label('bridgeexport') }} → {{ review.proposal.gateway.cluster }} ·
          {{ review.proposal.gateway.gateway }} · {{ label('gatewayRoutes') }}
          {{ review.proposal.gateway.routes }}
        </p>
        <p v-if="review.proposal.authority">
          {{ label('authority') }} · {{ review.proposal.current.authority }} →
          {{ review.proposal.authority }}
        </p>
        <div class="diff">
          <div>
            <b>{{ label('previous') }}</b>
            <pre>{{ JSON.stringify(review.proposal.current.policy, null, 2) }}</pre>
          </div>
          <div>
            <b>{{ label('next') }}</b>
            <pre>{{ JSON.stringify(review.proposal.policy, null, 2) }}</pre>
          </div>
        </div>
        <details>
          <summary>{{ label('resources') }}</summary>
          <pre>{{ JSON.stringify(review.proposal.preview.plans, null, 2) }}</pre>
        </details>
      </template>
    </a-modal>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { message } from 'ant-design-vue'
import Bindings from './Bindings.vue'
import { useMeshStore } from '@/stores/mesh'
import {
  listServices,
  listBridges,
  type BridgeStatus,
  listTargets,
  previewChange,
  publishChange,
  submitChange,
  decideChange,
  type Review,
  type Authority,
  type Change,
  type Calls,
  type ClientStatus,
  type Target,
  type ManagedService,
  type Policy,
  type Proposal
} from '@/api/service/platform'

const { t } = useI18n()
const label = (key: string) => t('managedDomain.' + key)
const meshStore = useMeshStore()
const router = useRouter()
const traditionalRules = ['routingRule', 'tagRule', 'dynamicConfig'] as const
const catalogs = computed(() => {
  const current = access.value
  return [
    ...(current?.traditional ? [{ type: 'Nacos', id: current.traditional }] : []),
    ...(current?.zookeeper ? [{ type: 'ZooKeeper', id: current.zookeeper }] : [])
  ]
})
function openTraditional(rule: (typeof traditionalRules)[number], catalog: string) {
  if (!catalogs.value.some((item) => item.id === catalog) || busy.value) return
  meshStore.mesh = catalog
  void router.push({ name: rule + 'Index' })
}
const targets = ref<Target[]>([])
const targetId = ref('')
const services = ref<ManagedService[]>([])
const current = ref<ManagedService>()
const secondary = computed(() => {
  const type = current.value?.binding.source.type
  return type === 'dual-zookeeper' ? 'zookeeper' : type === 'dual' ? 'nacos' : undefined
})
const registryDown = computed(
  () => !!(current.value?.nacosUnavailable || current.value?.zookeeperUnavailable)
)
const bridge = ref<BridgeStatus>()
const bridgeFailed = ref(false)
const review = ref<{ id: string; name: string; request: Change; proposal: Proposal }>()
const draft = ref<Required<Policy>>({ timeoutMillis: 0, maxRequests: 0, subsets: [] })
const authority = ref<Authority>()
const reason = ref('')
const decisionReason = ref('')
const reviews = computed(() => [...(current.value?.policy.reviews ?? [])].reverse())
const pendingReview = computed(() => reviews.value.some((item) => item.state === 'Pending'))
const loading = ref(false)
const failed = ref(false)
const busy = ref(false)
let sequence = 0
const refreshCount = ref(0)
const access = computed(() => targets.value.find((t) => t.id === targetId.value))
const unconfirmedClients = computed(() =>
  current.value?.coverage?.clients.some(
    (c) => !c.sdkVersion?.trim() || c.capabilities !== 'triple-v1'
  )
)
const canWrite = computed(() => !!access.value?.publish && !unconfirmedClients.value)
const permitted = (rollback?: number) =>
  rollback === undefined ? canWrite.value : !!access.value?.rollback
const versions = computed(() =>
  [...new Set(current.value?.instances.map((item) => item.version).filter(Boolean))].map(
    (value) => ({ label: value, value })
  )
)
const sum = computed(() => draft.value.subsets.reduce((n, s) => n + Number(s.weight), 0))
const valid = computed(
  () =>
    !draft.value.subsets.length ||
    (sum.value === 100 &&
      draft.value.subsets.every((s) => s.name && s.labels.version && Number.isInteger(s.weight)) &&
      new Set(draft.value.subsets.map((s) => s.labels.version)).size === draft.value.subsets.length)
)
const history = computed(() =>
  current.value
    ? [current.value.policy.current, ...(current.value.policy.history ?? []).slice().reverse()]
    : []
)
const status = computed(() => {
  const p = current.value?.policy
  if (!p || p.status.observed !== p.current.number || p.status.digest !== p.current.digest)
    return 'pending'
  return p.status.state === 'Written'
    ? 'written'
    : p.status.state === 'Failed'
      ? 'failed'
      : 'pending'
})

function stats(calls?: Calls) {
  if (!calls) return '—'
  const total = calls.successful + calls.errors
  return total
    ? total + ' / ' + calls.errors + ' / ' + (calls.elapsedMicros / total / 1000).toFixed(2) + ' ms'
    : '0'
}
function share(report: ClientStatus['report'], calls?: Calls) {
  const total = report?.destinations.reduce(
    (sum, dest) => sum + (dest.logical?.successful ?? 0) + (dest.logical?.errors ?? 0),
    0
  )
  return total && calls ? (((calls.successful + calls.errors) * 100) / total).toFixed(2) + '%' : '—'
}

function select(row?: ManagedService) {
  current.value = row
  review.value = undefined
  decisionReason.value = ''
  reason.value = ''
  authority.value = row?.policy.current.authority
  const policy = row?.policy.current.policy
  draft.value = {
    timeoutMillis: policy?.timeoutMillis ?? 0,
    maxRequests: policy?.maxRequests ?? 0,
    subsets: JSON.parse(JSON.stringify(policy?.subsets ?? []))
  }
}

function addVersion() {
  const version = versions.value.find(
    (v) => !draft.value.subsets.some((s) => s.labels.version === v.value)
  )
  if (version)
    draft.value.subsets.push({
      name: version.value,
      labels: { version: version.value },
      weight: Math.max(0, 100 - sum.value)
    })
}

function changeTarget() {
  select()
  services.value = []
  void refresh()
}

async function refresh() {
  const run = ++sequence
  bridge.value = undefined
  bridgeFailed.value = false
  loading.value = true
  failed.value = false
  try {
    if (!targets.value.length) {
      targets.value = (await listTargets()).data
      targetId.value =
        targets.value.find((t) => t.id === meshStore.mesh)?.id ?? targets.value[0]?.id ?? ''
    }
    if (run !== sequence) return
    if (targetId.value) {
      void listBridges(targetId.value)
        .then(({ data }) => {
          if (run === sequence) bridge.value = data
        })
        .catch(() => {
          if (run === sequence) bridgeFailed.value = true
        })
    }
    const result = targetId.value ? (await listServices(targetId.value)).data : []
    if (run !== sequence) return
    refreshCount.value++
    services.value = result
    select(result.find((item) => item.uid === current.value?.uid) ?? result[0])
  } catch {
    if (run === sequence) {
      failed.value = true
      services.value = []
      select()
    }
  } finally {
    if (run === sequence) loading.value = false
  }
}

async function preview(rollback?: number) {
  const row = current.value
  if (!row || busy.value || !permitted(rollback)) return
  const id = targetId.value
  const name = row.binding.name
  const request: Change = { expected: row.policy.current.number, reason: reason.value.trim() }
  if (rollback === undefined) {
    request.policy = JSON.parse(JSON.stringify(draft.value))
    if (secondary.value) request.authority = authority.value
  } else {
    request.rollback = rollback
    request.reason = request.reason || label('restore') + ' #' + rollback
  }
  busy.value = true
  try {
    const proposal = (await previewChange(id, name, request)).data
    if (
      proposal.serviceUid !== row.uid ||
      id !== targetId.value ||
      current.value?.uid !== row.uid
    ) {
      message.warning(label('stale'))
      return
    }
    const requestId = Array.from(crypto.getRandomValues(new Uint8Array(16)), (n) =>
      n.toString(16).padStart(2, '0')
    ).join('')
    review.value = {
      id,
      name,
      request: { ...request, digest: proposal.digest, requestId },
      proposal
    }
  } catch {
    review.value = undefined
  } finally {
    busy.value = false
  }
}

async function publish() {
  const change = review.value
  if (!change || busy.value || !permitted(change.request.rollback)) return
  busy.value = true
  try {
    if (access.value?.reviewRequired) {
      await submitChange(change.id, change.name, change.request)
      message.success(label('submittedForReview'))
    } else {
      await publishChange(change.id, change.name, change.request)
      message.success(label('submitted'))
    }
    review.value = undefined
    await refresh()
  } catch {
    // Keep the same request ID for retry when the response is lost.
  } finally {
    busy.value = false
  }
}
async function decide(item: Review, approve: boolean) {
  const row = current.value
  if (
    !row ||
    busy.value ||
    !decisionReason.value.trim() ||
    !access.value?.approve ||
    item.actor === access.value.subject ||
    item.state !== 'Pending'
  )
    return
  busy.value = true
  try {
    await decideChange(targetId.value, row.binding.name, {
      id: item.id,
      actor: item.actor,
      approve,
      rollback: item.request.rollback !== undefined,
      reason: decisionReason.value.trim()
    })
    message.success(label('reviewDone'))
    await refresh()
  } catch {
    // The HTTP client displays conflicts. Preserve the reviewer's comment.
  } finally {
    busy.value = false
  }
}
onMounted(refresh)
</script>

<style scoped>
.capabilities {
  margin-bottom: 14px;
  border-color: var(--da-border-subtle);
  border-radius: var(--da-radius-lg);
}
.capabilities p {
  margin: 6px 0;
}
.receipt {
  overflow-wrap: anywhere;
  border-top: 1px solid var(--da-border-subtle);
  padding: 12px 0;
}
.receipt summary {
  cursor: pointer;
  margin-bottom: 8px;
}
.managed {
  padding: 4px 0;
}
header,
.actions {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 14px;
  margin-bottom: 16px;
}
h2 {
  margin: 0;
  font-size: 18px;
  font-weight: 600;
  color: var(--da-text-primary);
}
h3 {
  margin: 0;
  font-size: 13.5px;
  font-weight: 600;
  color: var(--da-text-primary);
}
.workspace {
  display: grid;
  grid-template-columns: minmax(210px, 24%) minmax(0, 1fr);
  gap: 16px;
}
aside {
  align-self: start;
  border: 1px solid var(--da-border-subtle);
  border-radius: var(--da-radius-lg);
  background: var(--da-bg-surface);
  padding: 10px;
}
aside h3 {
  padding: 6px 10px 10px;
  border-bottom: 1px solid var(--da-border-subtle);
  margin-bottom: 6px;
}
aside button {
  display: grid;
  gap: 2px;
  text-align: left;
  background: transparent;
  cursor: pointer;
  border: 0;
  border-radius: var(--da-radius-sm);
  padding: 10px 12px;
  width: 100%;
  color: var(--da-text-default);
  overflow-wrap: anywhere;
  transition:
    background-color var(--da-duration-fast) ease,
    color var(--da-duration-fast) ease;
}
aside button:hover:not(.active) {
  background: var(--da-bg-hover);
}
aside button.active {
  background: var(--da-primary-soft);
  color: var(--da-primary);
}
aside span,
.muted {
  color: var(--da-text-muted);
  font-size: 12.5px;
}
.content {
  display: grid;
  gap: 14px;
  min-width: 0;
  grid-template-columns: minmax(0, 1fr);
}
.summary {
  display: grid;
  gap: 6px;
  margin-bottom: 16px;
  overflow-wrap: anywhere;
}
.subset {
  display: grid;
  grid-template-columns: 1fr 1fr 135px 70px;
  gap: 8px;
  margin-bottom: 10px;
}
.diff {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}
pre {
  background: var(--da-bg-subtle);
  border: 1px solid var(--da-border-subtle);
  border-radius: var(--da-radius-md);
  font-family: var(--da-font-mono);
  font-size: 12.5px;
  padding: 12px;
  overflow: auto;
  max-height: 360px;
}
summary {
  cursor: pointer;
  color: var(--da-primary);
  font-weight: 500;
}
@media (max-width: 900px) {
  .workspace,
  .diff {
    grid-template-columns: 1fr;
  }
  .subset {
    grid-template-columns: 1fr 1fr;
  }
  header {
    flex-wrap: wrap;
  }
}
</style>
