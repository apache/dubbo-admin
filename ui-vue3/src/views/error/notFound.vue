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
  <div class="not-found-shell">
    <div class="not-found-card da-panel">
      <img :src="dubbo" alt="Dubbo Admin" class="not-found-emblem" />
      <div class="not-found-code da-mono">404</div>
      <p class="not-found-tip">{{ $t('noPageTip') }}</p>
      <a-space :size="10">
        <a-button @click="goBack">{{ $t('goBack') }}</a-button>
        <a-button type="primary" @click="backHome">{{ $t('backHome') }}</a-button>
      </a-space>
    </div>
  </div>
</template>

<script setup lang="ts">
import { useRouter } from 'vue-router'
import dubbo from '@/assets/dubbo.png'

const router = useRouter()

const backHome = () => {
  router.push('/home')
}

const goBack = () => {
  router.back()
}
</script>
<style lang="less" scoped>
.not-found-shell {
  width: 100%;
  min-height: 100vh;
  display: flex;
  justify-content: center;
  align-items: center;
  padding: 24px;
  background: var(--da-bg-canvas);
}

.not-found-card {
  width: 100%;
  max-width: 420px;
  padding: 40px 32px;
  text-align: center;
  display: flex;
  flex-direction: column;
  align-items: center;
}

.not-found-emblem {
  width: 72px;
  height: 72px;
  object-fit: contain;
  margin-bottom: 16px;
  opacity: 0.9;
}

.not-found-code {
  font-size: 36px;
  font-weight: 700;
  line-height: 1.1;
  color: var(--da-text-primary);
  margin-bottom: 8px;
}

.not-found-tip {
  margin: 0 0 24px;
  font-size: 14px;
  color: var(--da-text-muted);
}
</style>
