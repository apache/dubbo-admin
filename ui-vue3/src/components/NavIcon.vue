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
  <span v-if="antdComponent" class="da-nav-icon" aria-hidden="true">
    <component :is="antdComponent" />
  </span>
</template>

<script setup lang="ts">
import { computed, type Component } from 'vue'
import {
  ApartmentOutlined,
  AuditOutlined,
  ApiOutlined,
  AppstoreOutlined,
  BarChartOutlined,
  BranchesOutlined,
  BugOutlined,
  CalendarOutlined,
  CloudServerOutlined,
  ClusterOutlined,
  CodeOutlined,
  CodeSandboxOutlined,
  ContainerOutlined,
  ControlOutlined,
  DashboardOutlined,
  DeploymentUnitOutlined,
  FileTextOutlined,
  FormOutlined,
  LineChartOutlined,
  NodeIndexOutlined,
  PlayCircleOutlined,
  ProfileOutlined,
  SettingOutlined,
  SlidersOutlined,
  TagOutlined
} from '@ant-design/icons-vue'

const ANTD_ICONS: Record<string, Component> = {
  ApartmentOutlined,
  AuditOutlined,
  ApiOutlined,
  AppstoreOutlined,
  BarChartOutlined,
  BranchesOutlined,
  BugOutlined,
  CalendarOutlined,
  CloudServerOutlined,
  ClusterOutlined,
  CodeOutlined,
  CodeSandboxOutlined,
  ContainerOutlined,
  ControlOutlined,
  DashboardOutlined,
  DeploymentUnitOutlined,
  FileTextOutlined,
  FormOutlined,
  LineChartOutlined,
  NodeIndexOutlined,
  PlayCircleOutlined,
  ProfileOutlined,
  SettingOutlined,
  SlidersOutlined,
  TagOutlined
}

const props = defineProps<{
  icon?: string
}>()

const antdComponent = computed<Component | undefined>(() => {
  if (!props.icon) return undefined
  const key = props.icon.startsWith('antd:') ? props.icon.slice('antd:'.length) : props.icon
  return ANTD_ICONS[key]
})
</script>

<style scoped lang="less">
.da-nav-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 1em;
  height: 1em;
  line-height: 1;
  flex-shrink: 0;
  vertical-align: middle;

  :deep(.anticon) {
    font-size: 0.96em;
    line-height: 1;
    margin: 0 !important;
  }
}
</style>
