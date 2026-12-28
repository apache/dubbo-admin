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
  <div class="__container_layout_header">
    <a-layout-header class="header">
      <div class="header-inner">
        <!-- Left: Collapse Trigger -->
        <div class="header-left">
          <button
            type="button"
            class="collapse-btn"
            :aria-label="collapsed ? 'Expand sidebar' : 'Collapse sidebar'"
            @click="collapsed = !collapsed"
          >
            <menu-unfold-outlined v-if="collapsed" />
            <menu-fold-outlined v-else />
          </button>
        </div>

        <!-- Center: Global Search -->
        <div class="header-center">
          <a-input-group @keyup.enter="globalSearch" class="search-group" compact>
            <a-select v-model:value="searchType" class="select-type">
              <a-select-option
                v-for="option in searchTypeOptions"
                :key="option.value"
                :value="option.value"
              >
                {{ option.label }}
              </a-select-option>
            </a-select>
            <a-auto-complete
              v-model:value="keywords"
              class="input-keywords"
              :placeholder="$t('globalSearchTip')"
              :options="candidates"
              @select="onSelect"
              @search="inputChange"
            />
            <a-button :icon="h(SearchOutlined)" class="search-icon" @click="globalSearch" />
          </a-input-group>
        </div>

        <!-- Right: Registry Context Switcher -->
        <div class="header-right">
          <div class="mesh-switcher">
            <span class="mesh-label">{{ $t('registryCenter') }}</span>
            <a-select
              class="mesh-select"
              :value="meshStore.mesh"
              :options="
                meshes.map((x) => ({
                  value: x.id,
                  label: x.name
                }))
              "
              @change="changeMesh"
            />
          </div>
        </div>
      </div>
    </a-layout-header>
  </div>
</template>

<script setup lang="ts">
import { MenuFoldOutlined, MenuUnfoldOutlined, SearchOutlined } from '@ant-design/icons-vue'
import { type ComponentInternalInstance, onMounted } from 'vue'
import { computed, getCurrentInstance, h, inject, reactive, ref, watch } from 'vue'
import { PROVIDE_INJECT_KEY } from '@/base/enums/ProvideInject'
import { debounce } from 'lodash'
import type { SelectOption } from '@/types/common.ts'
import { searchApplications } from '@/api/service/app'
import { searchInstances } from '@/api/service/instance'
import { searchService } from '@/api/service/service'
import { useRouter } from 'vue-router'
import { type MeshOption, resolveActiveMesh, useMeshStore } from '@/stores/mesh'
import { meshesSearch } from '@/api/service/globalSearch'

const {
  appContext: {
    config: { globalProperties }
  }
} = getCurrentInstance() as ComponentInternalInstance

const collapsed = inject(PROVIDE_INJECT_KEY.COLLAPSED) as any

const meshes = ref<MeshOption[]>([])
const meshStore = useMeshStore()
const refreshCurrentRoute: any = inject(PROVIDE_INJECT_KEY.LAYOUT_ROUTE_KEY)
const changeMesh = (value: any) => {
  meshStore.mesh = value
  refreshCurrentRoute()
}

onMounted(async () => {
  const { data } = await meshesSearch()
  const meshList = Array.isArray(data) ? data : []
  meshes.value = meshList
  const resolvedMesh = resolveActiveMesh(meshStore.mesh, meshList)
  if (resolvedMesh !== meshStore.mesh) {
    meshStore.mesh = resolvedMesh
    refreshCurrentRoute?.()
  }
})

const searchTypeOptions = reactive([
  {
    label: computed(() => globalProperties.$t('application')),
    value: 'applications'
  },
  {
    label: computed(() => globalProperties.$t('instance')),
    value: 'instances'
  },
  {
    label: computed(() => globalProperties.$t('service')),
    value: 'services'
  }
])
const searchType = ref(searchTypeOptions[0].value)

const keywords = ref('')

const onSearch = async () => {
  const params = {
    keywords: keywords.value
  }

  const runSearch = async (searchFunc: Function, labelKey: string) => {
    const {
      data: { list }
    } = await searchFunc(params)

    candidates.value = list.map((item: any) => ({
      label: item[labelKey],
      value: item[labelKey]
    }))
  }

  switch (searchType.value) {
    case 'applications':
      await runSearch(searchApplications, 'appName')
      break
    case 'instances':
      await runSearch(searchInstances, 'name')
      break
    case 'services':
      await runSearch(searchService, 'serviceName')
      break
    default:
      break
  }
}

watch(searchType, async () => {
  await onSearch()
})

const candidates = ref<Array<SelectOption>>([])
const inputChange = debounce(onSearch, 300)
const router = useRouter()
const globalSearch = () => {
  router.replace(`/resources/${searchType.value}/list?query=${keywords.value}`)
}
const onSelect = () => {}
</script>
<style lang="less" scoped>
.__container_layout_header {
  container-type: inline-size;
  .header {
    height: 60px;
    line-height: 60px;
    background: #ffffff;
    border-bottom: 1px solid #eef0f4;
    padding: 0 20px;
  }

  .header-inner {
    height: 100%;
    display: grid;
    grid-template-columns: 1fr auto 1fr;
    align-items: center;
    gap: 16px;
  }

  .header-left {
    display: flex;
    align-items: center;
    justify-self: start;
  }

  .header-center {
    display: flex;
    align-items: center;
    justify-self: center;
  }

  .header-right {
    display: flex;
    align-items: center;
    justify-self: end;
  }

  .collapse-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 34px;
    height: 34px;
    border: none;
    border-radius: 6px;
    background: transparent;
    color: #475569;
    font-size: 17px;
    cursor: pointer;
    transition:
      background-color 0.15s ease,
      color 0.15s ease;

    &:hover {
      background: #f1f5f9;
      color: #0f172a;
    }
  }

  .mesh-switcher {
    display: inline-flex;
    align-items: center;
    gap: 8px;
  }

  .mesh-label {
    font-size: 13px;
    font-weight: 500;
    color: #64748b;
    white-space: nowrap;
  }

  .mesh-select {
    min-width: 168px;
  }

  .search-group {
    display: flex;
    align-items: center;

    .select-type {
      width: 96px;
    }

    .input-keywords {
      width: clamp(180px, 22vw, 300px);

      :deep(.ant-select-selector) {
        box-shadow: none;
      }
    }

    .search-icon {
      width: 34px;
    }
  }
}

@media (max-width: 900px) {
  .__container_layout_header {
    .mesh-label {
      display: none;
    }

    .search-group .input-keywords {
      width: 150px;
    }
  }
}
@container (max-width: 570px) {
  .__container_layout_header {
    .header {
      height: auto;
      padding: 8px 12px;
    }
    .header-inner {
      grid-template-columns: auto minmax(0, 1fr);
      gap: 6px;
      line-height: normal;
    }
    .header-center {
      grid-row: 2;
      grid-column: 1 / -1;
    }
    .header-center,
    .header-right,
    .mesh-switcher,
    .mesh-select {
      min-width: 0;
      width: 100%;
    }
    .search-group .input-keywords {
      flex: 1;
      min-width: 0;
    }
  }
}
</style>
