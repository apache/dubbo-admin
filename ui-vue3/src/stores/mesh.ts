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
import { ref } from 'vue'
import { defineStore } from 'pinia'

export interface MeshOption {
  id: string
  name?: string
  type?: string
}

export function resolveActiveMesh(
  currentMesh: string,
  meshes: MeshOption[] | null | undefined
): string {
  if (!Array.isArray(meshes) || meshes.length === 0) {
    return ''
  }
  if (currentMesh && meshes.some((item) => item?.id === currentMesh)) {
    return currentMesh
  }
  return meshes[0]?.id ?? ''
}

export const useMeshStore = defineStore('mesh', {
  state: () => ({
    mesh: ref('')
  }),
  persist: true
})
