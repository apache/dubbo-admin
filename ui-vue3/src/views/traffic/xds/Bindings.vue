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
  <a-alert v-if="failed" type="error" show-icon :message="label('bindingFailure')" />
  <details v-else-if="rows.length" class="bindings">
    <summary>
      {{ label('bindings') }} · {{ rows.length }}
      <a-tag v-if="unresolved" color="orange">{{ label('unresolved') }} {{ unresolved }}</a-tag>
    </summary>
    <a-table
      size="small"
      row-key="digest"
      :data-source="rows"
      :pagination="{ pageSize: 5 }"
      :scroll="{ x: 720 }"
    >
      <a-table-column key="consumer" :title="label('consumers')">
        <template #default="{ record }"
          ><strong>{{ record.consumer.application }}</strong
          ><br />{{ record.consumer.service }} · {{ record.consumer.account }}</template
        >
      </a-table-column>
      <a-table-column key="contract" :title="label('interface')">
        <template #default="{ record }"
          ><code>{{ record.consumer.contract.interface }}</code
          ><br />{{ record.consumer.contract.group || '—' }} /
          {{ record.consumer.contract.version || '—' }} ·
          {{ record.consumer.contract.protocol }}</template
        >
      </a-table-column>
      <a-table-column key="assignment" :title="label('mode')">
        <template #default="{ record }">
          <a-tag :color="record.state === 'Resolved' ? 'green' : 'orange'">{{
            label(record.state)
          }}</a-tag
          >{{ label(record.current.mode) }}<br />
          <code>{{
            record.resolved?.target ??
            record.current.choice?.target ??
            (record.state === 'Resolved' ? record.options[0]?.target : '')
          }}</code>
          <div v-if="record.resolved">{{ record.resolved.application }}</div>
        </template>
      </a-table-column>
      <a-table-column key="action" title="">
        <template #default="{ record }"
          ><a-button size="small" @click="edit(record)">{{
            label('bindingDetails')
          }}</a-button></template
        >
      </a-table-column>
    </a-table>
  </details>
  <a-modal
    :open="!!active"
    :title="label('bindings')"
    :ok-text="label('saveBinding')"
    :ok-button-props="{ disabled: !allowed }"
    :confirm-loading="busy"
    :closable="!busy"
    @cancel="close"
    @ok="save"
  >
    <template v-if="active">
      <p>
        {{ active.consumer.application }} · {{ active.consumer.service }} /
        {{ active.consumer.account }}
      </p>
      <p>
        <code>{{ active.consumer.contract.interface }}</code> ·
        {{ active.consumer.contract.group || '—' }} /
        {{ active.consumer.contract.version || '—' }} · {{ active.consumer.contract.protocol }}
      </p>
      <a-form layout="vertical" :disabled="busy || !canBind">
        <a-form-item :label="label('mode')">
          <a-radio-group v-model:value="mode">
            <a-radio-button v-for="type in ['Auto', 'Pin', 'Disabled']" :key="type" :value="type">{{
              label(type)
            }}</a-radio-button>
          </a-radio-group>
        </a-form-item>
        <a-form-item v-if="mode === 'Pin'" :label="label('selectTarget')">
          <a-radio-group v-model:value="choice"
            ><a-space direction="vertical">
              <a-radio v-for="item in active.options" :key="item.id" :value="item.id"
                >{{ item.target }} · {{ item.application }} / {{ item.account }}</a-radio
              >
            </a-space></a-radio-group
          >
        </a-form-item>
        <a-alert type="info" :message="label('bindingHelp')" show-icon />
        <a-form-item :label="label('reason')"
          ><a-input v-model:value="reason" :maxlength="500"
        /></a-form-item>
      </a-form>
      <p
        v-for="entry in [active.current, ...active.history.slice().reverse()].filter(
          (v) => v.number
        )"
        :key="entry.number"
      >
        #{{ entry.number }} · {{ label(entry.mode) }} {{ entry.choice?.target }} ·
        {{ entry.actor }} · {{ entry.reason }} · {{ entry.created }}
      </p>
    </template>
  </a-modal>
</template>
<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { message } from 'ant-design-vue'
import { listBindings, updateBinding, type Mapping } from '@/api/service/platform'
const props = defineProps<{ id: string; canBind: boolean; version: number }>()
const emit = defineEmits<{ changed: [] }>()
const { t } = useI18n()
const label = (key: string) => t('managedDomain.' + key)
const active = ref<Mapping>()
const rows = ref<Mapping[]>([])
const mode = ref<Mapping['current']['mode']>('Auto')
const choice = ref('')
const reason = ref('')
const busy = ref(false)
const failed = ref(false)
const unresolved = computed(
  () => rows.value.filter((item) => item.state !== 'Resolved' && item.state !== 'Disabled').length
)
const allowed = computed(
  () =>
    !!active.value &&
    props.canBind &&
    !!reason.value.trim() &&
    !busy.value &&
    (mode.value !== 'Pin' || active.value.options.some((item) => item.id === choice.value))
)
let sequence = 0
watch(
  () => [props.version, props.id],
  async () => {
    const run = ++sequence
    try {
      const response = await listBindings(props.id)
      if (run !== sequence) return
      rows.value = response.data
      failed.value = false
    } catch {
      if (run === sequence) failed.value = true
    }
  },
  { immediate: true }
)
function edit(row: Mapping) {
  active.value = row
  mode.value = row.current.mode
  choice.value = row.current.choice?.id ?? ''
  reason.value = ''
}
function close() {
  if (!busy.value) active.value = undefined
}
async function save() {
  const row = active.value
  if (!row || !allowed.value) return
  busy.value = true
  try {
    await updateBinding(props.id, {
      consumer: row.consumer,
      mode: mode.value,
      choice: mode.value === 'Pin' ? choice.value : undefined,
      reason: reason.value.trim(),
      digest: row.digest
    })
    message.success(label('submitted'))
    active.value = undefined
    emit('changed')
  } catch {
    message.warning(label('stale'))
  } finally {
    busy.value = false
  }
}
</script>
<style scoped>
.bindings {
  padding: 16px 0;
  overflow-wrap: anywhere;
}
summary {
  cursor: pointer;
  font-weight: 600;
  margin-bottom: 12px;
}
code {
  overflow-wrap: anywhere;
}
</style>
