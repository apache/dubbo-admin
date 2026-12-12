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
  <div class="__container_services_tabs_param_route">
    <a-card class="route-card" size="small">
      <template #title>
        <span class="route-title"
          >{{ $t('serviceDomain.routeLabel') }} #{{ (props?.index ?? 0) + 1 }}</span
        >
      </template>
      <template #extra>
        <a-button danger type="text" size="small" @click="emit('deleteParamRoute', props.index)">
          <DeleteOutlined />
          {{ $t('serviceDomain.deleteRoute') }}
        </a-button>
      </template>
      <a-form :labelCol="{ style: { width: '104px' } }">
        <a-form-item :label="$t('serviceDomain.selectMethod')">
          <a-select
            v-model:value="props.paramRouteForm.method"
            show-search
            style="width: 240px"
          >
            <a-select-option v-for="(item, index) in selectArr" :value="item.value" :key="index">
              {{ item.label }}
            </a-select-option>
          </a-select>
        </a-form-item>
        <a-form-item :label="$t('serviceDomain.methodParams')">
          <div class="sub-section">
            <div class="sub-toolbar">
              <a-button type="dashed" size="small" @click="addFunctionParams">
                + {{ $t('serviceDomain.addParam') }}
              </a-button>
            </div>
            <a-table
              size="small"
              :columns="functionParamsColumn"
              :data-source="props.paramRouteForm.conditions"
              :pagination="false"
            >
              <template #bodyCell="{ column, index: idx }">
                <template v-if="column.dataIndex === 'index'">
                  <a-input v-model:value="props.paramRouteForm.conditions[idx].index" />
                </template>
                <template v-if="column.dataIndex === 'relation'">
                  <a-input v-model:value="props.paramRouteForm.conditions[idx].relation" />
                </template>
                <template v-if="column.dataIndex === 'value'">
                  <a-input v-model:value="props.paramRouteForm.conditions[idx].value" />
                </template>
                <template v-if="column.dataIndex === 'handle'">
                  <a-flex justify="space-between">
                    <MinusOutlined
                      class="edit-icon"
                      :class="{ 'disabled-icon': props.paramRouteForm.conditions.length === 1 }"
                      @click="
                        props.paramRouteForm.conditions.length !== 1 && deleteFunctionParams(idx)
                      "
                    />
                  </a-flex>
                </template>
              </template>
            </a-table>
          </div>
        </a-form-item>
        <a-form-item :label="$t('serviceDomain.routeDestination')">
          <div class="sub-section">
            <div class="sub-toolbar">
              <a-button type="dashed" size="small" @click="addDestination">
                + {{ $t('serviceDomain.addDestination') }}
              </a-button>
            </div>
            <a-card
              v-for="(destinationItem, index) in props.paramRouteForm.destinations"
              :key="index"
              size="small"
              class="destination-card"
            >
              <template #title>
                <span class="dest-title"
                  >{{ $t('serviceDomain.destinationLabel') }} #{{ index + 1 }}</span
                >
              </template>
              <template #extra>
                <a-button type="link" size="small" @click="addDestinationCondition(index)">
                  + {{ $t('serviceDomain.addCondition') }}
                </a-button>
              </template>
              <a-table
                size="small"
                :columns="destinationColumn"
                :data-source="destinationItem.conditions"
                :pagination="false"
              >
                <template #bodyCell="{ column, index: idx, record }">
                  <template v-if="column.dataIndex === 'tag'">
                    <a-input v-model:value="record.tag" />
                  </template>
                  <template v-if="column.dataIndex === 'relation'">
                    <a-input v-model:value="record.relation" />
                  </template>
                  <template v-if="column.dataIndex === 'value'">
                    <a-input v-model:value="record.value" />
                  </template>
                  <template v-if="column.dataIndex === 'handle'">
                    <a-flex justify="space-between">
                      <MinusOutlined
                        :class="{
                          'disabled-icon':
                            props.paramRouteForm.destinations[index].conditions.length === 1 &&
                            props.paramRouteForm.destinations.length === 1
                        }"
                        class="edit-icon"
                        @click="deleteDestinationCondition(index, idx)"
                      />
                    </a-flex>
                  </template>
                </template>
              </a-table>
            </a-card>
          </div>
        </a-form-item>
      </a-form>
    </a-card>
  </div>
</template>

<script setup lang="ts">
import { computed, type PropType } from 'vue'
import { DeleteOutlined, MinusOutlined } from '@ant-design/icons-vue'

const emit = defineEmits(['deleteParamRoute'])
const props = defineProps({
  paramRouteForm: {
    type: Object,
    default: () => {}
  },
  index: {
    type: Number
  },
  methodOptions: {
    type: Array as PropType<Array<{ label: string; value: string }>>,
    default: () => []
  }
})

const selectArr = computed(() => {
  const opts = [...props.methodOptions]
  const currentMethod = props.paramRouteForm?.method
  if (
    typeof currentMethod === 'string' &&
    currentMethod &&
    !opts.some((item) => item.value === currentMethod)
  ) {
    opts.unshift({ label: currentMethod, value: currentMethod })
  }
  return opts
})

const functionParamsColumn = [
  {
    title: '参数索引',
    key: 'index',
    dataIndex: 'index',
    width: '30%'
  },
  {
    title: '关系',
    key: 'relation',
    dataIndex: 'relation',
    width: '30%'
  },
  {
    title: '值',
    key: 'value',
    dataIndex: 'value',
    width: '30%'
  },
  {
    title: '操作',
    key: 'handle',
    dataIndex: 'handle',
    width: '10%'
  }
]

const destinationColumn = [
  {
    title: '标签',
    key: 'tag',
    dataIndex: 'tag',
    width: '25%'
  },
  {
    title: '关系',
    key: 'relation',
    dataIndex: 'relation',
    width: '25%'
  },
  {
    title: '值',
    key: 'value',
    dataIndex: 'value',
    width: '25%'
  },
  {
    title: '操作',
    key: 'handle',
    dataIndex: 'handle',
    width: '10%'
  }
]

const addFunctionParams = () => {
  props.paramRouteForm.conditions.push({
    index: '',
    relation: '',
    value: ''
  })
}

const deleteFunctionParams = (idx: number) => {
  props.paramRouteForm.conditions.splice(idx, 1)
}

const addDestination = () => {
  props.paramRouteForm.destinations.push({
    conditions: [
      {
        tag: '',
        relation: '',
        value: ''
      }
    ],
    weight: 0
  })
}

const addDestinationCondition = (idx: number) => {
  props.paramRouteForm.destinations[idx].conditions.push({
    tag: '',
    relation: '',
    value: ''
  })
}

const deleteDestinationCondition = (idx: number, idy: number) => {
  const { destinations } = props.paramRouteForm
  const currentDest = destinations[idx]

  // If the current destination has only one condition and is not the last destination, delete the entire destination
  if (currentDest.conditions.length === 1 && destinations.length > 1) {
    destinations.splice(idx, 1)
    return
  }

  // Otherwise just delete the condition (ensure at least one condition remains)
  if (currentDest.conditions.length > 1) {
    currentDest.conditions.splice(idy, 1)
  }
}
</script>

<style lang="less" scoped>
.__container_services_tabs_param_route {
  margin-bottom: 16px;

  .route-card {
    width: 100%;
    border: 1px solid #e5e7eb;
    border-radius: 8px;

    :deep(.ant-card-head) {
      background: #fafbfc;
      border-bottom: 1px solid #eef0f4;
    }
  }

  .route-title,
  .dest-title {
    font-size: 13.5px;
    font-weight: 600;
    color: #1f2937;
  }

  .sub-section {
    width: 100%;
  }

  .sub-toolbar {
    margin-bottom: 8px;
  }

  .destination-card {
    margin-bottom: 10px;
    border: 1px solid #eef0f4;
    border-radius: 6px;

    &:last-child {
      margin-bottom: 0;
    }
  }

  .handle-form {
    width: 50px;
    justify-content: space-between;
  }

  .edit-icon {
    font-size: 16px;
    cursor: pointer;
  }

  .disabled-icon {
    color: #cbd5e1;
    cursor: not-allowed;
  }
}
</style>
