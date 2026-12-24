/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements.  See the NOTICE file distributed with
 * this work for additional information regarding copyright ownership.
 * The ASF licenses this file to You under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with
 * the License.  You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

import { computed, onBeforeUnmount, onMounted, ref, watch, type Ref } from 'vue'
import yaml from 'js-yaml'
import { HTTP_STATUS } from '@/base/http/constants'

export function useRuleYamlDetail(
  ruleName: Ref<string>,
  fetchDetail: (name: string) => Promise<any>,
  t: (key: string) => string
) {
  const yamlValue = ref('')
  const loading = ref(false)
  const isStale = ref(false)
  const loadError = ref('')
  const canCopy = computed(
    () => !loading.value && !isStale.value && !loadError.value && yamlValue.value.length > 0
  )

  let detailRequestSeq = 0
  let disposed = false

  const isLatestRequest = (seq: number, targetRuleName: string) =>
    !disposed && seq === detailRequestSeq && targetRuleName === ruleName.value

  const loadDetail = async () => {
    const seq = ++detailRequestSeq
    const targetRuleName = ruleName.value
    loading.value = true
    loadError.value = ''
    try {
      const res = await fetchDetail(targetRuleName)
      if (!isLatestRequest(seq, targetRuleName)) {
        return
      }
      if (res?.code !== HTTP_STATUS.SUCCESS || !res.data) {
        loadError.value = res?.message || t('routerRuleDomain.loadFailed')
        return
      }
      yamlValue.value = yaml.dump(res.data)
      isStale.value = false
    } catch (e: any) {
      if (!isLatestRequest(seq, targetRuleName)) {
        return
      }
      loadError.value = e?.message || t('routerRuleDomain.loadFailed')
    } finally {
      if (isLatestRequest(seq, targetRuleName)) {
        loading.value = false
      }
    }
  }

  const handleRollbackSuccess = () => {
    isStale.value = true
    loadError.value = ''
    void loadDetail()
  }

  watch(ruleName, (next, prev) => {
    if (prev !== undefined && next !== prev) {
      isStale.value = true
      yamlValue.value = ''
      void loadDetail()
    }
  })

  onMounted(() => {
    void loadDetail()
  })

  onBeforeUnmount(() => {
    disposed = true
    detailRequestSeq++
  })

  return {
    yamlValue,
    loading,
    isStale,
    loadError,
    canCopy,
    loadDetail,
    handleRollbackSuccess
  }
}
