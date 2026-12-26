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

import { useI18n } from 'vue-i18n'

export function useAuditLabels() {
  const { t, te } = useI18n()
  const label = (group: string, value: string) => {
    const key = 'operationAuditDomain.' + group + '.' + value
    return te(key) ? t(key) : value
  }
  const statusLabel = (value: string) =>
    value === 'success' || value === 'failure' ? t('operationAuditDomain.' + value) : value
  return { label, statusLabel }
}
export const statusClass = (value: string) =>
  value === 'success' ? 'is-active' : value === 'failure' ? 'is-danger' : 'is-inactive'
