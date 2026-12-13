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
  <div class="__container_app_config">
    <config-page :options="options">
      <template v-slot:form_log="{ current }">
        <a-form-item :label="$t('applicationDomain.operatorLog')" name="logFlag">
          <a-switch v-model:checked="current.form.logFlag"></a-switch>
        </a-form-item>
      </template>
      <template v-slot:form_flow="{ current }">
        <a-space direction="vertical" size="middle" class="flowWeight-box" style="width: 100%">
          <a-empty
            v-if="current.form.rules.length === 0"
            :description="$t('applicationDomain.emptyFlowWeight')"
            style="width: 100%"
          />
          <a-card
            :id="'flowWeight' + i"
            v-for="(item, i) in current.form.rules"
            :key="i"
            class="rule-card"
            size="small"
          >
            <template #title>
              <span class="rule-card-title"
                >{{ $t('applicationDomain.flowWeight') }} #{{ i + 1 }}</span
              >
            </template>
            <template #extra>
              <a-button danger type="text" size="small" @click="deleteFlowWeight(i)">
                <Icon icon="fluent:delete-12-filled" />
                {{ $t('applicationDomain.deleteItem') }}
              </a-button>
            </template>

            <a-form-item :name="'rules[' + i + '].weight'" :label="$t('applicationDomain.weight')">
              <a-input-number
                min="1"
                v-model:value="item.weight"
                style="width: 140px"
              ></a-input-number>
            </a-form-item>

            <a-form-item :label="$t('applicationDomain.scope')">
              <div class="scope-editor">
                <div class="scope-toolbar">
                  <a-button type="dashed" size="small" @click="addScopeItem(i)">
                    + {{ $t('applicationDomain.addCondition') }}
                  </a-button>
                </div>
                <a-table
                  class="compact-scope-table"
                  size="small"
                  :pagination="false"
                  :columns="scopeColumns"
                  :data-source="item.scope"
                  :row-key="(_record: any, index: number) => index"
                >
                  <template #bodyCell="{ column, record, index: scopeItemIndex }">
                    <template v-if="column.key === 'key'">
                      <a-form-item
                        :name="['rules', i, 'scope', scopeItemIndex, 'key']"
                        :key="`key-${i}-${scopeItemIndex}`"
                      >
                        <a-input v-model:value="record.key"></a-input>
                      </a-form-item>
                    </template>
                    <template v-if="column.key === 'condition'">
                      <a-form-item
                        :name="['rules', i, 'scope', scopeItemIndex, 'condition']"
                        :key="`condition-${i}-${scopeItemIndex}`"
                      >
                        <a-input v-model:value="record.condition"></a-input>
                      </a-form-item>
                    </template>
                    <template v-if="column.key === 'value'">
                      <a-form-item
                        :name="['rules', i, 'scope', scopeItemIndex, 'value']"
                        :key="`value-${i}-${scopeItemIndex}`"
                      >
                        <a-input v-model:value="record.value"></a-input>
                      </a-form-item>
                    </template>

                    <template v-if="column.key === 'operation'">
                      <a-form-item :key="`operation-${i}-${scopeItemIndex}`">
                        <a-button type="link" @click="deleteScopeItem(i, scopeItemIndex)">
                          {{ $t('applicationDomain.deleteItem') }}
                        </a-button>
                      </a-form-item>
                    </template>
                  </template>
                </a-table>
              </div>
            </a-form-item>
          </a-card>
        </a-space>
      </template>
      <template v-slot:form_gray="{ current }">
        <a-space direction="vertical" size="middle" style="width: 100%">
          <a-empty
            v-if="current.form.rules.length === 0"
            :description="$t('applicationDomain.emptyGray')"
            style="width: 100%"
          />
          <a-card v-for="(item, i) in current.form.rules" :key="i" class="rule-card" size="small">
            <template #title>
              <span class="rule-card-title">{{ $t('applicationDomain.gray') }} #{{ i + 1 }}</span>
            </template>
            <template #extra>
              <a-button danger type="text" size="small" @click="deleteGrayIsolation(i)">
                <Icon icon="fluent:delete-12-filled" />
                {{ $t('applicationDomain.deleteItem') }}
              </a-button>
            </template>

            <a-form-item :name="'rules[' + i + '].name'" :label="$t('applicationDomain.envName')">
              <a-input v-model:value="item.name" style="max-width: 320px"></a-input>
            </a-form-item>
            <a-form-item :label="$t('applicationDomain.scope')">
              <div class="scope-editor">
                <div class="scope-toolbar">
                  <a-button type="dashed" size="small" @click="addGrayScopeItem(i)">
                    + {{ $t('applicationDomain.addCondition') }}
                  </a-button>
                </div>
                <a-table
                  class="compact-scope-table"
                  size="small"
                  :pagination="false"
                  :columns="grayTableColumns"
                  :data-source="item.scope"
                  :row-key="(_record: any, index: number) => index"
                >
                  <template #bodyCell="{ column, record, index }">
                    <template v-if="column.key === 'label'">
                      <a-form-item
                        :name="['rules', i, 'scope', index, 'label']"
                        :key="`label-${i}-${index}`"
                      >
                        <a-input v-model:value="record.label"></a-input>
                      </a-form-item>
                    </template>
                    <template v-if="column.key === 'condition'">
                      <a-form-item
                        :name="['rules', i, 'scope', index, 'condition']"
                        :key="`gray-condition-${i}-${index}`"
                      >
                        <a-input v-model:value="record.condition"></a-input>
                      </a-form-item>
                    </template>
                    <template v-if="column.key === 'value'">
                      <a-form-item
                        :name="['rules', i, 'scope', index, 'value']"
                        :key="`gray-value-${i}-${index}`"
                      >
                        <a-input v-model:value="record.value"></a-input>
                      </a-form-item>
                    </template>
                    <template v-if="column.key === 'operation'">
                      <a-form-item :key="`gray-operation-${i}-${index}`">
                        <a-button type="link" @click="deleteGrayScopeItem(i, index)">
                          {{ $t('applicationDomain.deleteItem') }}
                        </a-button>
                      </a-form-item>
                    </template>
                  </template>
                </a-table>
              </div>
            </a-form-item>
          </a-card>
        </a-space>
      </template>
    </config-page>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, reactive } from 'vue'
import { useI18n } from 'vue-i18n'
import ConfigPage from '@/components/ConfigPage.vue'
import { Icon } from '@iconify/vue'
import {
  getAppGrayIsolation,
  getAppLogSwitch,
  getAppTrafficWeight,
  updateAppGrayIsolation,
  updateAppLogSwitch,
  updateAppTrafficWeight
} from '@/api/service/app'
import { useRoute } from 'vue-router'
import { scrollIntoView } from '@/utils/UIUtil'
import { HTTP_STATUS } from '@/base/http/constants'

const route = useRoute()
const { t } = useI18n()

const scopeColumns = computed(() => [
  { key: 'key', title: 'label' },
  { key: 'condition', title: 'condition' },
  { key: 'value', title: 'value' },
  { key: 'operation', title: t('applicationDomain.operation') }
])

let options: any = reactive({
  list: [
    {
      title: 'applicationDomain.operatorLog',
      key: 'log',
      form: {
        logFlag: false
      },
      submit: (form: any) => {
        return new Promise((resolve) => {
          resolve(updateLogFlag(form?.logFlag))
        })
      },
      reset(form: any) {
        form.logFlag = false
      }
    },
    {
      title: 'applicationDomain.flowWeight',
      key: 'flow',
      ext: {
        title: computed(() => t('applicationDomain.addFlowWeight')),
        fun(rules: any) {
          addFlowWeight()
          // 使用 nextTick 确保 DOM 已更新
          nextTick(() => {
            const index =
              options.list.find((item: any) => item.key === 'flow')?.form.rules.length - 1
            if (index >= 0) {
              scrollIntoView('flowWeight' + index)
            }
          })
        }
      },
      form: {
        rules: []
      },
      submit(form: {}) {
        return new Promise((resolve) => {
          resolve(updateFlowWeight())
        })
      },
      reset() {
        getFlowWeight()
      }
    },

    {
      title: 'applicationDomain.gray',
      key: 'gray',
      ext: {
        title: computed(() => t('applicationDomain.addGray')),
        fun() {
          addGrayIsolation()
        }
      },
      form: {
        rules: []
      },
      submit(form: {}) {
        return new Promise((resolve) => {
          resolve(updateGrayIsolation())
        })
      },
      reset() {
        getGrayIsolation()
      }
    }
  ],
  current: [0]
})

// Is execution log acquisition enabled?
const getLogFlag = async () => {
  const res = await getAppLogSwitch(<string>route.params?.pathId)
  if (res?.code == HTTP_STATUS.SUCCESS) {
    options.list.forEach((item: any) => {
      if (item.key === 'log') {
        item.form.logFlag = res.data.operatorLog
        return
      }
    })
  }
}

// Modify the execution log switch
const updateLogFlag = async (operatorLog: boolean) => {
  const res = await updateAppLogSwitch(<string>route.params?.pathId, operatorLog)
  if (res?.code == HTTP_STATUS.SUCCESS) {
    await getLogFlag()
  }
}

// Obtain flow weight
const getFlowWeight = async () => {
  const res = await getAppTrafficWeight(<string>route.params?.pathId)
  if (res?.code == HTTP_STATUS.SUCCESS) {
    options.list.forEach((item: any) => {
      if (item.key === 'flow') {
        item.form.rules = JSON.parse(JSON.stringify(res.data.flowWeightSets))
        //Separate the traffic weight data sent by the backend.
        item.form.rules.forEach((weight: any) => {
          weight.scope.forEach((scopeItem: any) => {
            scopeItem.label = scopeItem.key
            scopeItem.condition = scopeItem.value ? Object.keys(scopeItem.value)[0] : ''
            scopeItem.value = scopeItem.value ? Object.values(scopeItem.value)[0] : ''
          })
        })
      }
    })
  }
}

// Modify flow weight
const updateFlowWeight = async () => {
  let flowWeightSets: any = []
  options.list.forEach((item: any) => {
    if (item.key === 'flow') {
      item.form.rules.forEach((weight: any) => {
        let weightItemTem = {
          weight: weight.weight,
          scope: []
        }
        weight.scope.forEach((scopeItem: any) => {
          const { key, value, condition } = scopeItem
          let scopeItemTem = {
            key: scopeItem.label || key,
            value: {}
          }
          if (condition) {
            scopeItemTem.value[condition] = value
          }
          weightItemTem.scope.push(scopeItemTem)
        })
        flowWeightSets.push(weightItemTem)
      })
    }
  })
  const res = await updateAppTrafficWeight(<string>route.params?.pathId, flowWeightSets)
  if (res.code === HTTP_STATUS.SUCCESS) {
    await getFlowWeight()
  }
}

// add weight
const addFlowWeight = () => {
  options.list.forEach((item: any) => {
    if (item.key === 'flow') {
      item.form.rules.push({
        weight: 10,
        scope: [
          {
            key: '',
            condition: '',
            value: ''
          }
        ]
      })
    }
  })
}

// delete weightItem
const deleteFlowWeight = (index: number) => {
  options.list.forEach((item: any) => {
    if (item.key === 'flow') {
      item.form.rules.splice(index, 1)
    }
  })
}

// add scopeItem
const addScopeItem = (index: number) => {
  options.list.forEach((item: any) => {
    if (item.key === 'flow') {
      let newData = {
        key: '',
        condition: '',
        value: ''
      }
      // console.log("lhg",item.form.rules)
      item.form.rules[index].scope.push(newData)
      return
    }
  })
}

const deleteScopeItem = (weightIndex: number, scopeItemIndex: number) => {
  options.list.forEach((item: any) => {
    if (item.key === 'flow') {
      item.form.rules[weightIndex].scope.splice(scopeItemIndex, 1)
    }
  })
}

const grayTableColumns = [
  { key: 'label', title: 'label', dataIndex: 'label' },
  { key: 'condition', title: 'condition', dataIndex: 'condition' },
  { key: 'value', title: 'value', dataIndex: 'value' },
  { key: 'operation', title: 'operation', dataIndex: 'operation' }
]

// Obtain GrayIsolation
const getGrayIsolation = async () => {
  const res = await getAppGrayIsolation(<string>route.params?.pathId)
  if (res?.code == HTTP_STATUS.SUCCESS) {
    options.list.forEach((item: any) => {
      if (item.key === 'gray') {
        const graySets = res.data.graySets
        if (graySets.length > 0) {
          graySets.forEach((grayItem: any) => {
            grayItem.scope.forEach((scopeItem: any) => {
              scopeItem.label = scopeItem.key
              scopeItem.condition = scopeItem.value ? Object.keys(scopeItem.value)[0] : ''
              scopeItem.value = scopeItem.value ? Object.values(scopeItem.value)[0] : ''
            })
          })
        }
        item.form.rules = graySets
      }
    })
  }
}

// Modify GrayIsolation
const updateGrayIsolation = async () => {
  let graySets: any = []
  options.list.forEach((item: any) => {
    if (item.key === 'gray') {
      item.form.rules.forEach((grayItem: any) => {
        let grayItemTem = {
          name: grayItem.name,
          scope: []
        }
        grayItem.scope.forEach((scopeItem: any) => {
          const { key, value, condition } = scopeItem
          let scopeItemTem = {
            key: scopeItem.label,
            value: {}
          }
          if (condition) {
            scopeItemTem.value[condition] = value
          }
          grayItemTem.scope.push(scopeItemTem)
        })
        graySets.push(grayItemTem)
      })
    }
  })
  const res = await updateAppGrayIsolation(<string>route.params?.pathId, graySets)
  if (res.code === HTTP_STATUS.SUCCESS) {
    await getGrayIsolation()
  }
}

// add GrayIsolation
const addGrayIsolation = () => {
  options.list.forEach((item: any) => {
    if (item.key === 'gray') {
      item.form.rules.push({
        name: '',
        scope: [
          {
            key: '',
            condition: '',
            value: ''
          }
        ]
      })
    }
  })
}

const addGrayScopeItem = (index: number) => {
  options.list.forEach((item: any) => {
    if (item.key === 'gray') {
      let newData = {
        key: '',
        condition: '',
        value: ''
      }
      // console.log("lhg",item.form.rules)
      item.form.rules[index].scope.push(newData)
      return
    }
  })
}
// delete GrayIsolationItem
const deleteGrayScopeItem = (weightIndex: number, scopeItemIndex: number) => {
  options.list.forEach((item: any) => {
    if (item.key === 'gray') {
      item.form.rules[weightIndex].scope.splice(scopeItemIndex, 1)
    }
  })
}

// delete GrayIsolation
const deleteGrayIsolation = (index: number) => {
  options.list.forEach((item: any) => {
    if (item.key === 'gray') {
      item.form.rules.splice(index, 1)
    }
  })
}

onMounted(() => {
  getLogFlag()
  getFlowWeight()
  getGrayIsolation()
})
</script>
<style lang="less" scoped>
.__container_app_config {
  .flowWeight-box {
    width: 100%;
  }

  .rule-card {
    border: 1px solid #e5e7eb;
    border-radius: 8px;

    :deep(.ant-card-head) {
      background: #fafbfc;
      border-bottom: 1px solid #eef0f4;
    }
  }

  .rule-card-title {
    font-size: 13.5px;
    font-weight: 600;
    color: #1f2937;
  }

  .scope-editor {
    width: 100%;
  }

  .scope-toolbar {
    margin-bottom: 8px;
  }

  .compact-scope-table {
    width: 100%;

    :deep(.ant-form-item) {
      margin-bottom: 0;
    }
  }
}
</style>
