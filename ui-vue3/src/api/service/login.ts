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

import request from '@/base/http/request'
import { principalSignal } from '@/utils/AuthUtil'
import { accessTokenManager } from '@/auth/accessToken'

export interface AuthProvider {
  id: string
  displayName: string
  iconUrl?: string
}

export interface AuthConfiguration {
  methods: string[]
  providers: AuthProvider[]
  accessTokenEnabled?: boolean
}

export interface Principal {
  subject: string
  username: string
  email: string
  groups: string[]
  roles: string[]
  authType: string
  provider: string
}

export const login = (data: any): Promise<any> => {
  return request({
    url: '/auth/login',
    method: 'post',
    data: data,
    headers: { 'Content-Type': 'multipart/form-data' }
  })
}
export const logout = (): Promise<any> => {
  accessTokenManager.clear()
  return request({
    url: '/auth/logout',
    method: 'post'
  })
}

export const getAuthProviders = (): Promise<{ data: AuthConfiguration }> =>
  request({ url: '/auth/providers', method: 'get' })

export const getUserInfo = (): Promise<{ data: Principal }> =>
  request({ url: '/auth/userinfo', method: 'get', signal: principalSignal() })

export const issueAccessToken = (): Promise<{ data: boolean }> =>
  request({
    url: '/auth/token',
    method: 'post',
    signal: principalSignal(),
    headers: { 'X-AI-Cookie': '1' }
  })
