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
  <div class="router-rule-list">
    <search-table :search-domain="searchDomain">
      <template #customOperation>
        <a-button type="primary" @click="router.push(`${basePath}/edit`)">
          {{ t('routerRuleDomain.create', { rule: ruleLabel }) }}
        </a-button>
      </template>
      <template #bodyCell="{ text, column, record }">
        <template v-if="column.dataIndex === 'ruleName'">
          <RouterLink class="da-entity-link da-mono" :to="`${basePath}/edit/${record.ruleName}`">
            {{ text }}
          </RouterLink>
        </template>
        <template v-else-if="column.dataIndex === 'scope'">
          <span class="da-meta-tag">{{ text }}</span>
        </template>
        <template v-else-if="column.dataIndex === 'enabled'">
          <span class="da-status-badge" :class="text ? 'is-active' : 'is-inactive'">
            {{ text ? t('enabled') : t('disabled') }}
          </span>
        </template>
        <template v-else-if="column.dataIndex === 'operation'">
          <a-space :size="4">
            <a-button
              type="link"
              size="small"
              @click="router.push(`${basePath}/edit/${record.ruleName}`)"
              >{{ t('edit') }}</a-button
            >
            <a-popconfirm
              :title="t('routerRuleDomain.deleteConfirm', { ruleName: record.ruleName })"
              :ok-button-props="{ loading: removingRuleName === record.ruleName }"
              @confirm="remove(record.ruleName)"
            >
              <a-button
                type="link"
                size="small"
                danger
                :loading="removingRuleName === record.ruleName"
              >
                {{ t('delete') }}
              </a-button>
            </a-popconfirm>
          </a-space>
        </template>
      </template>
    </search-table>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, provide, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import router from '@/router'
import SearchTable from '@/components/SearchTable.vue'
import { SearchDomain } from '@/utils/SearchUtil'
import { PROVIDE_INJECT_KEY } from '@/base/enums/ProvideInject'
import {
  deleteRouterRuleAPI,
  searchRouterRuleAPI,
  type RouterRuleKind
} from '@/api/service/traffic'
import { HTTP_STATUS } from '@/base/http/constants'
import { message } from 'ant-design-vue'

const props = defineProps<{ kind: RouterRuleKind }>()
const { t } = useI18n()
const basePath = computed(
  () => `/traffic/${props.kind === 'affinity-rule' ? 'affinityRule' : 'scriptRule'}`
)
const ruleLabel = computed(() => t(props.kind === 'affinity-rule' ? 'affinityRule' : 'scriptRule'))
const removingRuleName = ref('')
const columns = [
  { title: 'ruleName', key: 'ruleName', dataIndex: 'ruleName' },
  { title: 'scope', key: 'scope', dataIndex: 'scope', width: 140 },
  { title: 'enabled', key: 'enabled', dataIndex: 'enabled', width: 120 },
  { title: 'operation', key: 'operation', dataIndex: 'operation', width: 180 }
]
const searchDomain = reactive(
  new SearchDomain(
    [{ label: 'serviceGovernance', param: 'keywords', placeholder: 'typeRoutingRules' }],
    (params: any) => searchRouterRuleAPI(props.kind, params),
    columns
  )
)

// remove deletes by public ruleName so the backend removes the same key that
// Dubbo consumers subscribe to.
async function remove(ruleName: string) {
  if (removingRuleName.value) return
  removingRuleName.value = ruleName
  try {
    const res = await deleteRouterRuleAPI(props.kind, ruleName)
    if (res.code === HTTP_STATUS.SUCCESS) {
      message.success(t('routerRuleDomain.deleteSuccess', { rule: ruleLabel.value }))
      await searchDomain.onSearch()
    }
  } catch (error: any) {
    message.error(error?.message || t('routerRuleDomain.deleteFailed'))
  } finally {
    removingRuleName.value = ''
  }
}

onMounted(() => searchDomain.onSearch())
provide(PROVIDE_INJECT_KEY.SEARCH_DOMAIN, searchDomain)
</script>

<style scoped>
.router-rule-list {
  height: 100%;
}

.rule-name-link {
  font-weight: 500;
}
</style>
