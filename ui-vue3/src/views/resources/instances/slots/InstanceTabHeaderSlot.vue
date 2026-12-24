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
  <TabHeaderTitle
    icon="CloudServerOutlined"
    :tooltip="$t('instance')"
    :title="instanceName"
    copyable
  >
    <span class="da-status-badge" :class="lifecycleBadgeClass(instanceLifecycleState)">
      {{ instanceLifecycleState }}
    </span>
  </TabHeaderTitle>
</template>

<script lang="ts" setup>
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import TabHeaderTitle from '@/components/TabHeaderTitle.vue'
import { getInstanceDetail } from '@/api/service/instance'
import { INSTANCE_LIFECYCLE_COLOR, statusBadgeClass } from '@/base/constants'

const route = useRoute()
const instanceName = computed(() => String(route.params?.name || ''))
const instanceLifecycleState = ref('Unknown')

const lifecycleBadgeClass = (state?: string) => {
  return statusBadgeClass(INSTANCE_LIFECYCLE_COLOR[(state || 'UNKNOWN').toUpperCase()])
}

const fetchInstanceLifecycleState = async () => {
  const name = route.params?.name
  if (!name) {
    instanceLifecycleState.value = 'Unknown'
    return
  }

  try {
    const { data } = await getInstanceDetail(
      {
        instanceName: name,
        instanceIP: route.params?.pathId
      },
      {
        silentError: true
      }
    )
    instanceLifecycleState.value = data?.lifecycleState || 'Unknown'
  } catch {
    instanceLifecycleState.value = 'Unknown'
  }
}

watch(() => [route.params?.name, route.params?.pathId], fetchInstanceLifecycleState, {
  immediate: true
})
</script>
