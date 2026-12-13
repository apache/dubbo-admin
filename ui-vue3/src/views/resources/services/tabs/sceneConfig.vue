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
  <div class="container-services-tabs-scene-config">
    <config-page
      v-model:activeIndex="activeIndex"
      :options="options"
      :loading="loadingConfig"
      :load-error="loadError"
      @retry="reloadCurrentConfig"
    >
      <template v-slot:form_timeout="{ current }">
        <a-form-item :label="$t('serviceDomain.timeout')" name="timeout">
          <a-input-number
            v-model:value="current.form.timeout"
            addon-after="ms"
            style="width: 150px"
          />
        </a-form-item>
      </template>
      <template v-slot:form_retryNum="{ current }">
        <a-form-item :label="$t('serviceDomain.retryNum')" name="retryNum">
          <a-input-number
            v-model:value="current.form.retryNum"
            addon-after="次"
            style="width: 150px"
          />
        </a-form-item>
      </template>
      <template v-slot:form_sameAreaFirst="{ current }">
        <a-form-item :label="$t('serviceDomain.sameAreaFirst')" name="sameAreaFirst">
          <a-radio-group v-model:value="current.form.sameAreaFirst" button-style="solid">
            <a-radio-button :value="false">{{ $t('serviceDomain.closed') }}</a-radio-button>
            <a-radio-button :value="true">{{ $t('serviceDomain.opened') }}</a-radio-button>
          </a-radio-group>
        </a-form-item>
      </template>
      <template v-slot:form_paramRoute="{ current }">
        <a-form-item name="paramRoute" :label-col="{ style: { width: '0px' } }">
          <div class="param-route">
            <a-empty
              v-if="!current.form.paramRoute || current.form.paramRoute.length === 0"
              :description="$t('serviceDomain.emptyParamRoute')"
            />
            <template v-else>
              <ParamRoute
                v-for="(item, index) in current.form.paramRoute"
                :key="index"
                :paramRouteForm="item"
                :index="index"
                :methodOptions="methodOptions"
                @deleteParamRoute="deleteParamRoute"
              />
            </template>
          </div>
        </a-form-item>
      </template>
    </config-page>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import ParamRoute from './paramRoute.vue'
import ConfigPage from '@/components/ConfigPage.vue'
import {
  getParamRouteAPI,
  getServiceIntraRegionPriorityAPI,
  getServiceMethodsAPI,
  getServiceRetryAPI,
  getServiceTimeoutAPI,
  updateParamRouteAPI,
  updateServiceIntraRegionPriorityAPI,
  updateServiceRetryAPI,
  updateServiceTimeoutAPI
} from '@/api/service/service'
import { useRoute } from 'vue-router'
import { HTTP_STATUS } from '@/base/http/constants'

const route = useRoute()
const { t } = useI18n()

const options: any = reactive({
  list: [
    // timeout
    {
      title: 'serviceDomain.timeout',
      key: 'timeout',
      form: {
        timeout: 1000
      },
      submit: (form: any) => {
        return new Promise((resolve) => {
          resolve(updateServiceTimeout(form?.timeout))
        })
      },
      async reset(form: any) {
        await getServiceTimeout()
      }
    },
    // retryNum
    {
      title: 'serviceDomain.retryNum',
      key: 'retryNum',
      form: {
        retryNum: 0
      },
      submit: (form: any) => {
        return new Promise((resolve) => {
          resolve(updateServiceRetry(form?.retryNum))
        })
      },
      async reset(form: any) {
        await getServiceRetry()
      }
    },
    // sameAreaFirst
    {
      title: 'serviceDomain.sameAreaFirst',
      key: 'sameAreaFirst',
      form: {
        sameAreaFirst: false
      },
      submit: (form: any) => {
        return new Promise((resolve) => {
          resolve(updateServiceIntraRegionPriority(form?.sameAreaFirst))
        })
      },
      async reset(form: any) {
        await getServiceIntraRegionPriority()
      }
    },
    // paramRoute
    {
      title: 'serviceDomain.paramRoute',
      key: 'paramRoute',
      ext: {
        title: computed(() => t('serviceDomain.addParamRoute')),
        fun() {
          addParamRoute()
        }
      },
      form: {
        paramRoute: []
      },
      submit: (form: any) => {
        return new Promise((resolve) => {
          resolve(updateParamRoute(form?.paramRoute))
        })
      },
      reset(form: any) {
        return new Promise((resolve) => {
          resolve(getParamRoute())
        })
      }
    }
  ],
  current: [0]
})

const methodOptions = ref<Array<{ label: string; value: string }>>([])

const getServiceMethods = async () => {
  const { pathId: serviceName, group, version } = route.params
  const res = await getServiceMethodsAPI({
    serviceName: String(serviceName || ''),
    group: group ? String(group) : undefined,
    version: version ? String(version) : undefined
  })
  const rawList = Array.isArray(res?.data) ? res.data : []
  const seen = new Set<string>()
  const opts: Array<{ label: string; value: string }> = []
  for (const m of rawList) {
    const name = m?.methodName
    if (typeof name === 'string' && name && !seen.has(name)) {
      seen.add(name)
      opts.push({ label: name, value: name })
    }
  }
  methodOptions.value = opts
}

const addParamRoute = () => {
  options.list.forEach((item: any) => {
    if (item.key === 'paramRoute') {
      const newData = {
        method: methodOptions.value[0]?.value || '',
        conditions: [
          {
            index: '',
            relation: '=',
            value: ''
          }
        ],
        destinations: [
          {
            conditions: [
              {
                tag: '',
                relation: '=',
                value: ''
              }
            ],
            weight: 100
          }
        ]
      }
      item.form.paramRoute.push(newData)
    }
  })
}

const updateParamRoute = async () => {
  const { pathId: serviceName, group, version } = route.params
  for (const item of options.list) {
    if (item.key === 'paramRoute') {
      const routes = item.form.paramRoute || []
      for (const routeItem of routes) {
        if (!routeItem?.method || !String(routeItem.method).trim()) {
          throw new Error(t('serviceDomain.methodRequired'))
        }
      }
      await updateParamRouteAPI({
        serviceName: serviceName,
        group: group || '',
        version: version || '',
        routes
      })
      await getParamRoute()
    }
  }
}
const deleteParamRoute = (index: number) => {
  options.list.forEach((item: any) => {
    if (item.key === 'paramRoute') {
      item.form.paramRoute.splice(index, 1)
    }
  })
}

const getParamRoute = async () => {
  const { pathId: serviceName, group, version } = route.params
  const params = {
    serviceName,
    group,
    version
  }
  const res = await getParamRouteAPI(params)
  if (res.code === HTTP_STATUS.SUCCESS) {
    options.list.forEach((item: any) => {
      if (item.key === 'paramRoute') {
        item.form.paramRoute = res.data?.routes || []
      }
    })
  }
}

// get timeout
const getServiceTimeout = async () => {
  const { pathId: serviceName, group, version } = route.params
  const params = {
    serviceName,
    group: group || '',
    version: version || ''
  }
  const res = await getServiceTimeoutAPI(params)
  options.list.forEach((item: any) => {
    if (item.key === 'timeout') {
      item.form.timeout = res.data.timeout
    }
  })
}

// update timeout
const updateServiceTimeout = async (timeout: number) => {
  const { pathId: serviceName, group, version } = route.params
  const data = {
    serviceName,
    group: group || '',
    version: version || '',
    timeout
  }
  await updateServiceTimeoutAPI(data)
  await getServiceTimeout()
}

// get service retry
const getServiceRetry = async () => {
  const { pathId: serviceName, group, version } = route.params
  const params = {
    serviceName,
    group: group || '',
    version: version || ''
  }
  const res = await getServiceRetryAPI(params)
  options.list.forEach((item: any) => {
    if (item.key === 'retryNum') {
      item.form.retryNum = res.data.retryTimes
    }
  })
}

// update service retry
const updateServiceRetry = async (retryTimes: number) => {
  const { pathId: serviceName, group, version } = route.params
  const data = {
    serviceName,
    group: group || '',
    version: version || '',
    retryTimes
  }
  await updateServiceRetryAPI(data)
  await getServiceRetry()
}

const getServiceIntraRegionPriority = async () => {
  const { pathId: serviceName, group, version } = route.params
  const params = {
    serviceName,
    group: group || '',
    version: version || ''
  }
  const res: any = await getServiceIntraRegionPriorityAPI(params)
  options.list.forEach((item: any) => {
    if (item.key === 'sameAreaFirst') {
      item.form.sameAreaFirst = res.data?.enabled
    }
  })
}

const updateServiceIntraRegionPriority = async (enabled: boolean) => {
  const { pathId: serviceName, group, version } = route.params
  const data = {
    serviceName,
    group: group || '',
    version: version || '',
    enabled
  }
  await updateServiceIntraRegionPriorityAPI(data)
  await getServiceIntraRegionPriority()
}

const loadingConfig = ref(false)
const loadError = ref('')
let loadRequestSeq = 0

// Load data for a specific config item by key
const loadConfigData = async (key: string) => {
  const reqSeq = ++loadRequestSeq
  loadingConfig.value = true
  loadError.value = ''
  try {
    switch (key) {
      case 'timeout':
        await getServiceTimeout()
        break
      case 'retryNum':
        await getServiceRetry()
        break
      case 'sameAreaFirst':
        await getServiceIntraRegionPriority()
        break
      case 'paramRoute':
        await getParamRoute()
        try {
          await getServiceMethods()
        } catch (methodErr) {
          console.warn('Failed to load service methods:', methodErr)
        }
        break
    }
  } catch (error) {
    console.error(`Failed to load ${key}:`, error)
    if (reqSeq === loadRequestSeq) {
      loadError.value = t('configPage.loadFailed')
    }
  } finally {
    if (reqSeq === loadRequestSeq) {
      loadingConfig.value = false
    }
  }
}

const activeIndex = ref(0)

const reloadCurrentConfig = () => {
  const currentKey = options.list[activeIndex.value]?.key
  if (currentKey) {
    loadConfigData(currentKey)
  }
}

// Watch for tab changes and load data (always reload on tab switch)
watch(
  activeIndex,
  (newIndex: number) => {
    options.current = [newIndex]
    const currentKey = options.list[newIndex]?.key
    if (currentKey) {
      loadConfigData(currentKey)
    }
  },
  { immediate: true }
)

onMounted(() => {
  // Data loading is handled by the watch when tabs are switched
})
</script>

<style lang="less" scoped>
.container-services-tabs-scene-config {
  .item-content {
    margin-right: 20px;
  }

  .item-input {
    width: 200px;
  }

  .item-icon {
    margin-left: 15px;
    font-size: 18px;
  }

  .param-route {
    width: 100%;

    .add-route-button-wrapper {
      margin-top: 16px;
      width: 100%;
    }
  }
}

.item-content {
  margin-right: 10px;
  color: rgba(0, 0, 0, 0.85);
  font-weight: 500;
}

.item-icon {
  color: #1890ff;
  margin-left: 10px;
  cursor: pointer;
  transition: color 0.3s;
}

.item-icon:hover {
  color: #40a9ff;
}

.item-input {
  width: 120px;
}

.scene-config-pane {
  padding: 16px;
  background-color: #f5f5f5;
  border-radius: 6px;
  margin-bottom: 16px;
  border: 1px solid #e8e8e8;
}

.pane-content {
  background-color: white;
  padding: 16px;
  border-radius: 6px;
  box-shadow: 0 2px 8px rgba(0, 0, 0, 0.08);
  border: 1px solid #f0f0f0;
}
</style>
