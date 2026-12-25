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
  <div class="__container_resources_application_index">
    <search-table :search-domain="searchDomain">
      <template #bodyCell="{ text, record, column }">
        <template v-if="column.dataIndex === 'registryClusters'">
          <a-space :size="4" wrap>
            <span v-for="t in text" :key="t" class="da-meta-tag">{{ t }}</span>
          </a-space>
        </template>
        <template v-else-if="column.dataIndex === 'deployClusters'">
          <a-space :size="4" wrap>
            <span v-for="t in text" :key="t" class="da-meta-tag">{{ t }}</span>
          </a-space>
        </template>
        <template v-else-if="column.dataIndex === 'instanceCount'">
          <span class="da-tabular">{{ text }}</span>
        </template>
        <template v-else-if="column.dataIndex === 'appName'">
          <a-tooltip :title="text">
            <span
              class="da-entity-link da-mono"
              @click="router.push(`/resources/applications/detail/${record[column.key]}`)"
            >
              {{ text }}
            </span>
          </a-tooltip>
        </template>
      </template>
    </search-table>
  </div>
</template>

<script setup lang="ts">
import { onMounted, provide, reactive, watch } from 'vue'
import { searchApplications } from '@/api/service/app'
import SearchTable from '@/components/SearchTable.vue'
import { SearchDomain, sortString } from '@/utils/SearchUtil'
import { PROVIDE_INJECT_KEY } from '@/base/enums/ProvideInject'
import router from '@/router'
import { PRIMARY_COLOR } from '@/base/constants'
import { useRoute } from 'vue-router'

let route = useRoute()
let query = route.query['query']
let __null = PRIMARY_COLOR
let columns = [
  // {
  //   title: 'idx',
  //   key: 'idx',
  //   dataIndex: 'idx',
  //   width: 50
  // },
  {
    title: 'appName',
    key: 'appName',
    dataIndex: 'appName',
    // sorter: (a: any, b: any) => sortString(a.appName, b.appName),
    width: 140,
    ellipsis: true
  },
  {
    title: 'applicationDomain.instanceCount',
    key: 'instanceCount',
    dataIndex: 'instanceCount',
    width: 100
    // sorter: (a: any, b: any) => sortString(a.instanceCount, b.instanceCount)
  },
  {
    title: 'applicationDomain.deployClusters',
    key: 'deployClusters',
    dataIndex: 'deployClusters',
    width: 120
  },
  {
    title: 'applicationDomain.registryClusters',
    key: 'registryClusters',
    dataIndex: 'registryClusters',
    width: 200
  }
]
const searchDomain = reactive(
  new SearchDomain(
    [
      {
        label: 'appName',
        param: 'keywords',
        defaultValue: query,
        placeholder: 'typeAppName',
        style: {
          width: '200px'
        }
      }
    ],
    searchApplications,
    columns
  )
)

onMounted(() => {
  searchDomain.onSearch()
  searchDomain.tableStyle = {
    scrollX: '100'
  }
})

provide(PROVIDE_INJECT_KEY.SEARCH_DOMAIN, searchDomain)
watch(route, (a, b) => {
  searchDomain.queryForm['keywords'] = a.query['query']
  searchDomain.onSearch()
  console.log(a)
})
</script>
<style lang="less" scoped>
.search-table-container {
  min-height: 60vh;

  //max-height: 70vh; //overflow: auto;
}
</style>
