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
  <div class="__container_tagRule_detail">
    <a-flex style="width: 100%">
      <a-col :span="isDrawerOpened ? 24 - sliderSpan : 24" class="left">
        <a-card>
          <a-space style="width: 100%" direction="vertical" size="middle">
            <a-row>
              <a-flex justify="end" style="width: 100%">
                <a-button
                  type="text"
                  style="color: #0a90d5"
                  @click="isDrawerOpened = !isDrawerOpened"
                >
                  字段说明
                  <DoubleLeftOutlined v-if="!isDrawerOpened" />
                  <DoubleRightOutlined v-else />
                </a-button>
              </a-flex>
              <a-card title="基础信息" style="width: 100%" class="_detail">
                <a-form layout="horizontal">
                  <a-row style="width: 100%">
                    <a-col :span="12">
                      <a-form-item label="规则粒度" required> 应用</a-form-item>
                      <a-form-item label="容错保护">
                        <a-switch
                          v-model:checked="baseInfo.faultTolerantProtection"
                          checked-children="开"
                          un-checked-children="关"
                        />
                      </a-form-item>
                      <a-form-item label="运行时生效">
                        <a-switch
                          v-model:checked="baseInfo.runtime"
                          checked-children="开"
                          un-checked-children="关"
                        />
                      </a-form-item>
                    </a-col>
                    <a-col :span="12">
                      <a-form-item label="作用对象" required>
                        <a-input
                          disabled
                          v-model:value="baseInfo.objectOfAction"
                          style="width: 200px"
                        />
                      </a-form-item>
                      <a-form-item label="立即启用">
                        <a-switch
                          v-model:checked="baseInfo.enable"
                          checked-children="开"
                          un-checked-children="关"
                        />
                      </a-form-item>
                      <a-form-item label="优先级">
                        <a-input-number min="1" v-model:value="baseInfo.priority" />
                      </a-form-item>
                    </a-col>
                  </a-row>
                </a-form>
              </a-card>
            </a-row>

            <a-alert
              v-if="loadError"
              type="error"
              show-icon
              :message="loadError"
              description="请在 YAML 页修正后再使用表单"
            />
            <a-card title="标签列表" style="width: 100%" class="_detail">
              <a-card v-for="(tagItem, tagItemIndex) in tagList" :key="tagItemIndex">
                <template #title>
                  <a-space align="center">
                    <div>路由【{{ tagItemIndex + 1 }}】</div>
                    <a-tooltip>
                      <template #title
                        >{{ generateDescription(tagItem, baseInfo.objectOfAction) }}
                      </template>
                      <div
                        style="
                          max-width: 400px;
                          overflow: hidden;
                          text-overflow: ellipsis;
                          white-space: nowrap;
                        "
                      >
                        {{ generateDescription(tagItem, baseInfo.objectOfAction) }}
                      </div>
                    </a-tooltip>
                  </a-space>
                </template>

                <a-form layout="horizontal">
                  <a-space style="width: 100%" direction="vertical" size="large">
                    <a-flex justify="end">
                      <Icon
                        @click="deleteTagItem(tagItemIndex)"
                        class="action-icon"
                        icon="tdesign:delete"
                      />
                    </a-flex>
                    <a-form-item label="标签名" required>
                      <a-input placeholder="隔离环境名" v-model:value="tagItem.tagName" />
                    </a-form-item>
                    <a-form-item label="作用范围" required>
                      <a-card>
                        <a-space style="width: 100%" direction="vertical">
                          <a-form-item label="匹配条件类型">
                            <a-radio-group
                              v-model:value="tagItem.scope.type"
                              :options="matchConditionTypeOptions"
                              @change="ensureLabelRow(tagItem)"
                            />
                          </a-form-item>
                          <a-space align="start" style="width: 100%" direction="horizontal">
                            <a-tag :bordered="false" color="processing">
                              {{ tagItem.scope.type }}
                            </a-tag>
                            <a-table
                              v-if="tagItem.scope.type === 'labels'"
                              :pagination="false"
                              :columns="labelsColumns"
                              :data-source="tagItem.scope?.labels"
                            >
                              <template #bodyCell="{ column, record, index: labelItemIndex }">
                                <template v-if="column.key === 'myKey'">
                                  <a-input placeholder="label key" v-model:value="record.myKey" />
                                </template>
                                <template v-if="column.key === 'condition'">
                                  <a-select
                                    v-model:value="record.condition"
                                    style="width: 120px"
                                    :options="labelConditionOptions"
                                  ></a-select>
                                </template>
                                <template v-if="column.key === 'value'">
                                  <a-input placeholder="label value" v-model:value="record.value" />
                                </template>
                                <template v-else-if="column.key === 'operation'">
                                  <a-space align="center">
                                    <Icon
                                      icon="tdesign:remove"
                                      class="action-icon"
                                      @click="deleteLabelItem(tagItemIndex, labelItemIndex)"
                                    />
                                    <Icon
                                      class="action-icon"
                                      icon="tdesign:add"
                                      @click="addLabelItem(tagItemIndex)"
                                    />
                                  </a-space>
                                </template>
                              </template>
                            </a-table>
                            <a-space v-else align="start">
                              <a-select
                                style="width: 120px"
                                v-model:value="tagItem.scope.addresses.condition"
                                :options="conditionOptions"
                              />
                              <a-textarea
                                style="width: 500px"
                                v-model:value="tagItem.scope.addresses.addressesStr"
                                placeholder='地址列表，如有多个用"，"隔开'
                              />
                            </a-space>
                          </a-space>
                        </a-space>
                      </a-card>
                    </a-form-item>
                  </a-space>
                </a-form>
              </a-card>
            </a-card>
            <a-button @click="addTag" type="primary" :disabled="!!loadError"> 增加标签</a-button>
          </a-space>
        </a-card>
      </a-col>

      <a-col :span="isDrawerOpened ? sliderSpan : 0" class="right">
        <a-card v-if="isDrawerOpened" class="sliderBox">
          <div>
            <a-descriptions title="字段说明" :column="1">
              <a-descriptions-item label="key">
                作用对象<br />
                可能的值：Dubbo应用名或者服务名
              </a-descriptions-item>
              <a-descriptions-item label="scope">
                规则粒度<br />
                可能的值：application, service
              </a-descriptions-item>
              <a-descriptions-item label="force">
                容错保护<br />
                可能的值：true, false<br />
                描述：如果为true，则路由筛选后若没有可用的地址则会直接报异常；如果为false，则会从可用地址中选择完成RPC调用
              </a-descriptions-item>
              <a-descriptions-item label="runtime">
                运行时生效<br />
                可能的值：true, false<br />
                描述：如果为true，则该rule下的所有路由将会实时生效；若为false，则只有在启动时才会生效
              </a-descriptions-item>
            </a-descriptions>
          </div>
        </a-card>
      </a-col>
    </a-flex>
    <a-affix :offset-bottom="10">
      <div class="bottom-action-footer">
        <a-space align="center" size="large">
          <a-button
            type="primary"
            :loading="loading"
            :disabled="!!loadError"
            @click="updateTagRule"
          >
            确认</a-button
          >
          <a-button> 取消</a-button>
        </a-space>
      </div>
    </a-affix>
  </div>
</template>

<script setup lang="ts">
import { inject, onMounted, reactive, ref, watch } from 'vue'
import { DoubleLeftOutlined, DoubleRightOutlined } from '@ant-design/icons-vue'
import { message } from 'ant-design-vue'
import { useRoute } from 'vue-router'
import { Icon } from '@iconify/vue'
import { getTagRuleDetailAPI, updateTagRuleAPI } from '@/api/service/traffic'
import { isNil } from 'lodash'
import { PROVIDE_INJECT_KEY } from '@/base/enums/ProvideInject'
import { HTTP_STATUS } from '@/base/http/constants'
import {
  ensureLabelRow,
  formItemToTag,
  hasIncompleteLabel,
  INCOMPLETE_LABEL_ERROR,
  tagsShapeError,
  tagToFormItem
} from '../tagFormItem'

const TAB_STATE = inject(PROVIDE_INJECT_KEY.TAB_LAYOUT_STATE) as any

onMounted(async () => {
  if (!isNil(TAB_STATE.tagRule)) {
    const {
      configVersion,
      priority,
      enabled = true,
      force = false,
      key,
      scope,
      runtime = true,
      tags
    } = TAB_STATE.tagRule
    baseInfo.configVersion = configVersion
    baseInfo.priority = priority
    baseInfo.enable = enabled
    baseInfo.faultTolerantProtection = force
    baseInfo.objectOfAction = key
    baseInfo.ruleGranularity = scope
    baseInfo.runtime = runtime
    loadTags(tags)
  } else {
    await getTagRuleDetail()
  }
})
const route = useRoute()

const isDrawerOpened = ref(false)
const loading = ref(false)

const sliderSpan = ref(8)

const generateDescription = (tagItem: any, serviceName: string): string => {
  let description = `对于应用 ${serviceName || '未指定'}，将满足 `
  const conditions: string[] = []

  if (tagItem.scope?.type === 'labels' && tagItem.scope.labels?.length > 0) {
    tagItem.scope.labels.forEach((label: any) => {
      let keyDesc = ''
      if (label.myKey === 'method') {
        keyDesc = '请求方法'
      } else if (label.myKey?.startsWith('args[')) {
        const index = label.myKey.match(/\[(\d+)\]/)?.[1]
        if (index !== undefined) {
          keyDesc = `第 ${parseInt(index) + 1} 个参数`
        } else {
          keyDesc = `标签 ${label.myKey || '未指定'}`
        }
      } else {
        keyDesc = `标签 ${label.myKey || '未指定'}`
      }

      let conditionDesc = ''
      const value = label.value || '未指定'
      switch (label.condition) {
        case 'exact':
          conditionDesc = `exact ${value}`
          break
        case 'regex':
          conditionDesc = `regex ${value}`
          break
        case 'prefix':
          conditionDesc = `prefix ${value}`
          break
        case 'noempty':
          conditionDesc = `noempty`
          break
        case 'empty':
          conditionDesc = `empty`
          break
        case 'wildcard':
          conditionDesc = `wildcard ${value}`
          break
        case '!=': // Although usually for addresses, include for flexibility
          conditionDesc = `!= ${value}`
          break
        default:
          conditionDesc = `${label.condition || '未知关系'} ${value}`
      }
      if (label.condition !== 'empty' && label.condition !== 'noempty' && !label.value) {
        conditions.push(`${keyDesc} 未填写`)
      } else {
        conditions.push(`${keyDesc} ${conditionDesc}`)
      }
    })
  } else if (tagItem.scope?.type === 'addresses' && tagItem.scope.addresses?.addressesStr) {
    conditions.push(`地址 等于 [${tagItem.scope.addresses.addressesStr}]`)
  }

  if (conditions.length === 0) {
    description += '任意请求'
  } else {
    description += conditions.join(' 且 ')
  }

  description += ` 的实例，打上 ${tagItem.tagName || '未指定'} 标签，划入 ${tagItem.tagName || '未指定'} 的隔离环境`
  return description
}

// base info
const baseInfo = reactive({
  ruleGranularity: 'application',
  objectOfAction: 'shop-user',
  enable: true,
  faultTolerantProtection: true,
  runtime: true,
  priority: 1,
  configVersion: ''
})

watch(baseInfo, (newVal) => {
  const { enable, objectOfAction, runtime, ruleGranularity } = newVal
  TAB_STATE.tagRule = {
    ...TAB_STATE.tagRule,
    enabled: enable,
    key: objectOfAction,
    runtime,
    scope: ruleGranularity
  }
})

const matchConditionTypeOptions = ref([
  {
    label: 'labels',
    value: 'labels'
  },
  {
    label: 'addresses',
    value: 'addresses'
  }
])

const labelConditionOptions = ref([
  {
    label: 'exact',
    value: 'exact'
  },
  {
    label: 'regex',
    value: 'regex'
  },
  {
    label: 'prefix',
    value: 'prefix'
  },
  {
    label: 'noempty',
    value: 'noempty'
  },
  {
    label: 'empty',
    value: 'empty'
  },
  {
    label: 'wildcard',
    value: 'wildcard'
  }
])

// Tag rule addresses select instances; they have no exclusion operator.
const conditionOptions = ref([
  {
    label: '=',
    value: '='
  }
])

const labelsColumns = ref([
  {
    title: '键',
    dataIndex: 'myKey',
    key: 'myKey'
  },
  {
    title: '关系',
    dataIndex: 'condition',
    key: 'condition'
  },
  {
    title: '值',
    dataIndex: 'value',
    key: 'value'
  },
  {
    title: '操作',
    dataIndex: 'operation',
    key: 'operation'
  }
])

// tag list
const tagList = ref<any[]>([])

// loadError is set when the tags of the rule do not fit the form. The form then
// keeps the YAML draft untouched and blocks saving until the draft is fixed.
const loadError = ref('')

const loadTags = (tags: any) => {
  loadError.value = tagsShapeError(tags)
  if (loadError.value) {
    message.error(loadError.value)
    return
  }
  tagList.value = (tags ?? []).map(tagToFormItem)
}

watch(
  tagList,
  (newVal) => {
    if (loadError.value) {
      return
    }
    TAB_STATE.tagRule = {
      ...TAB_STATE.tagRule,
      tags: newVal.map(formItemToTag)
    }
  },
  {
    deep: true
  }
)
const deleteLabelItem = (tagItemIndex: number, labelItemIndex: number) => {
  const scope = tagList.value[tagItemIndex].scope
  scope.labels.splice(labelItemIndex, 1)
  // A tag without labels selects by addresses.
  if (scope.labels.length === 0) {
    scope.type = 'addresses'
  }
}

const addLabelItem = (tagItemIndex: number) => {
  tagList.value[tagItemIndex].scope.labels.push({
    myKey: '',
    condition: 'exact',
    value: ''
  })
}

const addTag = () => {
  tagList.value.push({
    tagName: '',
    scope: {
      type: 'labels',
      labels: [
        {
          myKey: '',
          condition: '',
          value: ''
        }
      ],
      addresses: {
        condition: '=',
        addressesStr: ''
      }
    }
  })
}

const deleteTagItem = (tagItemIndex: number) => {
  tagList.value.splice(tagItemIndex, 1)
}

// Get label routing details
const getTagRuleDetail = async () => {
  const res = await getTagRuleDetailAPI(route.params?.ruleName as string)
  if (res.code === HTTP_STATUS.SUCCESS) {
    const { configVersion, priority, enabled, force, key, runtime, scope, tags } = res.data || {}
    baseInfo.configVersion = configVersion
    baseInfo.priority = priority
    baseInfo.enable = enabled
    baseInfo.faultTolerantProtection = force
    baseInfo.runtime = runtime
    baseInfo.ruleGranularity = scope
    baseInfo.objectOfAction = key
    loadTags(tags)
  }
}

const updateTagRule = async () => {
  if (loadError.value) {
    message.error(loadError.value)
    return
  }
  if (hasIncompleteLabel(tagList.value)) {
    message.error(INCOMPLETE_LABEL_ERROR)
    return
  }
  loading.value = true
  try {
    const {
      ruleGranularity,
      objectOfAction,
      enable,
      faultTolerantProtection,
      runtime,
      priority,
      configVersion
    } = baseInfo
    const data = {
      configVersion,
      scope: ruleGranularity,
      key: objectOfAction,
      priority,
      enabled: enable,
      force: faultTolerantProtection,
      runtime,
      tags: tagList.value.map(formItemToTag)
    }
    const res = await updateTagRuleAPI(route.params?.ruleName as string, data)
    if (res.code === HTTP_STATUS.SUCCESS) {
      message.success('update success')
      TAB_STATE.tagRule = null
      await getTagRuleDetail()
    }
  } catch (e: any) {
    message.error(e?.message || String(e))
  } finally {
    loading.value = false
  }
}
</script>

<style scoped lang="less">
.__container_tagRule_detail {
  .action-icon {
    font-size: 17px;
    margin-left: 10px;
    cursor: pointer;
  }

  .match-condition-type-label {
    min-width: 100px;
    text-align: center;
  }

  .bottom-action-footer {
    width: 100%;
    background-color: white;
    height: 50px;
    display: flex;
    align-items: center;
    padding-left: 20px;
    box-shadow: 0 -2px 4px rgba(0, 0, 0, 0.1);
    /* 添加顶部阴影 */
  }

  .sliderBox {
    margin-left: 5px;
    max-height: 530px;
    overflow: auto;
  }

  &:deep(.left.ant-col) {
    transition: all 0.5s ease;
  }

  &:deep(.right.ant-col) {
    transition: all 0.5s ease;
  }
}
</style>
