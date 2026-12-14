/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements. See the NOTICE file distributed with
 * this work for additional information regarding copyright ownership.
 * The ASF licenses this file to You under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with
 * the License. You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

import request from '@/base/http/request'

export interface Target {
  subject?: string
  approve?: boolean
  reviewRequired?: boolean
  traditional?: string
  zookeeper?: string
  id: string
  namespace: string
  publish: boolean
  bind: boolean
  rollback: boolean
}
export interface Subset {
  name: string
  labels: { version: string }
  weight: number
}
export interface Policy {
  timeoutMillis?: number
  maxRequests?: number
  subsets?: Subset[]
}
export interface Revision {
  approvedBy?: string
  authority?: Authority
  number: number
  policy: Policy
  actor: string
  reason: string
  created: string
  digest: string
}
export interface Calls {
  successful: number
  errors: number
  elapsedMicros: number
}
export interface ClientStatus {
  hits?: { cluster: string; state: string; pod?: string; version?: string }[]
  sdkVersion?: string
  capabilities?: string
  pod: string
  uid: string
  application: string
  observed: string
  state: string
  report?: {
    metadataReads?: { confirmed: number; center: number; direct: number }
    route?: string
    target: string
    connection: string
    ready: boolean
    available: number
    timeoutMillis: number
    resources: { kind: string; name: string; status: string; version: string; acceptedAt: number }[]
    destinations: {
      cluster: string
      weight: number
      maxRequests: number
      successful: number
      errors: number
      elapsedMicros: number
      logical?: Calls
    }[]
  }
}
export interface ManagedService {
  nacosUnavailable?: boolean
  zookeeperUnavailable?: boolean
  coverage?: {
    observed: number
    verified: number
    expected: number
    matched: number
    rejected: number
    clients: ClientStatus[]
  }
  uid: string
  application: string
  binding: {
    name: string
    namespace: string
    servicePort: number
    source: { type: string; clusterId: string }
  }
  instances: {
    sdkVersion?: string
    metadataRevision?: string
    kubernetes: boolean
    nacos: boolean
    zookeeper?: boolean
    served?: Calls
    pod: string
    uid: string
    version: string
    ip: string
    ready: boolean
    registered: boolean
    available: boolean
  }[]
  contracts: { interface: string; group: string; version: string; protocol: string }[]
  consumers: string[]
  policy: {
    reviews?: Review[]
    current: Revision
    history: Revision[]
    status: {
      state: string
      observed: number
      digest: string
      detail?: string
      resources?: {
        kind: string
        name: string
        uid: string
        resourceVersion: string
        digest: string
      }[]
    }
  }
  error?: string
}
export type Authority = 'kubernetes' | 'nacos' | 'zookeeper' | 'union'
export type Change = {
  authority?: Authority
  expected: number
  reason: string
  policy?: Policy
  rollback?: number
  digest?: string
  requestId?: string
}
export interface Decision {
  id: string
  actor: string
  approve: boolean
  reason: string
  rollback: boolean
}
export interface Review {
  id: string
  actor: string
  request: Change
  submitted: string
  expires: string
  state: 'Pending' | 'Approved' | 'Rejected' | 'Expired'
  decision?: Decision & { reviewer: string }
  decided?: string
}
export interface Projection {
  clients?: {
    expected: number
    matched: number
    rejected: number
    withSuccess: number
    withErrors: number
  }
  cluster: string
  service: string
  gateway: string
  routes: number
  revision: number
  routeName?: string
}
export interface BridgeStatus {
  peer?: string
  sides: {
    direction: 'export' | 'import'
    state: 'Missing' | 'Invalid' | 'Expired' | 'Current'
    issued?: string
    expires?: string
    items: Projection[]
  }[]
}
export interface Proposal {
  gateway?: Projection
  authority?: Authority
  serviceUid: string
  current: Revision
  policy: Policy
  digest: string
  preview: { hostname: string; plans: unknown[] }
}

const root = '/control-plane/targets'
const services = (id: string) => root + '/' + encodeURIComponent(id) + '/services'
const call = <T>(url: string, data?: Change | BindingChange | Decision): Promise<{ data: T }> =>
  request({ url, method: data ? 'post' : 'get', data })
export const listTargets = () => call<Target[]>(root)
export const listBridges = (id: string) =>
  call<BridgeStatus>(root + '/' + encodeURIComponent(id) + '/bridges')
export const listServices = (id: string) => call<ManagedService[]>(services(id))
export const previewChange = (id: string, name: string, data: Change) =>
  call<Proposal>(services(id) + '/' + encodeURIComponent(name) + '/preview', data)
export const publishChange = (id: string, name: string, data: Change) =>
  call<Revision>(services(id) + '/' + encodeURIComponent(name) + '/publish', data)

export const submitChange = (id: string, name: string, data: Change) =>
  call<Review>(services(id) + '/' + encodeURIComponent(name) + '/submit', data)
export const decideChange = (id: string, name: string, data: Decision) =>
  call<Review>(services(id) + '/' + encodeURIComponent(name) + '/review', data)

export interface Mapping {
  consumer: {
    application: string
    service: string
    account: string
    contract: ManagedService['contracts'][number]
  }
  state: string
  digest: string
  current: Assignment
  history: Assignment[]
  resolved?: Choice
  options: Choice[]
}
interface Choice {
  id: string
  application: string
  target: string
  account: string
}
interface Assignment {
  number: number
  mode: 'Pin' | 'Auto' | 'Disabled'
  choice?: Choice
  reason: string
  actor: string
  created: string
}
interface BindingChange {
  consumer: Mapping['consumer']
  mode: Assignment['mode']
  choice?: string
  reason: string
  digest: string
}

const bindings = (id: string) => root + '/' + encodeURIComponent(id) + '/bindings'
export const listBindings = (id: string) => call<Mapping[]>(bindings(id))
export const updateBinding = (id: string, data: BindingChange) =>
  call<Assignment>(bindings(id), data)
