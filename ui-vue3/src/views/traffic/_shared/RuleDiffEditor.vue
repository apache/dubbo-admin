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
  <div ref="editorEl" class="rule-diff-editor" :style="{ height: editorHeight }"></div>
</template>

<script lang="ts" setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import '@/components/editor/workers'
import * as monaco from 'monaco-editor'

const props = defineProps({
  original: {
    type: String,
    default: ''
  },
  modified: {
    type: String,
    default: ''
  },
  height: {
    type: [String, Number],
    default: '420px'
  },
  language: {
    type: String as () => 'auto' | 'json' | 'yaml' | 'plaintext',
    default: 'auto'
  },
  renderSideBySide: {
    type: Boolean,
    default: true
  }
})

let diffEditor: monaco.editor.IStandaloneDiffEditor | null = null
const editorEl = ref<HTMLElement | null>(null)
const editorHeight = computed(() =>
  typeof props.height === 'number' ? `${props.height}px` : props.height
)
const isJsonDocument = (value: string) => {
  const trimmed = value.trim()
  if (!trimmed) {
    return false
  }
  try {
    JSON.parse(trimmed)
    return true
  } catch {
    return false
  }
}
const editorLanguage = computed(() => {
  if (props.language !== 'auto') {
    return props.language
  }
  return isJsonDocument(props.original || '') && isJsonDocument(props.modified || '')
    ? 'json'
    : 'plaintext'
})

const disposeModels = () => {
  // The diff editor does not own models passed through setModel. Dispose the
  // previous pair before each rebuild so Monaco workers do not retain snapshots.
  const model = diffEditor?.getModel()
  diffEditor?.setModel(null)
  model?.original.dispose()
  model?.modified.dispose()
}

const render = () => {
  if (!diffEditor) {
    return
  }
  disposeModels()
  // Models are recreated when language changes; a disposed model must never be
  // reused after Monaco has detached it from the editor.
  const originalModel = monaco.editor.createModel(props.original || '', editorLanguage.value)
  const modifiedModel = monaco.editor.createModel(props.modified || '', editorLanguage.value)
  diffEditor.setModel({ original: originalModel, modified: modifiedModel })
}

onMounted(() => {
  if (!editorEl.value) {
    return
  }
  diffEditor = monaco.editor.createDiffEditor(editorEl.value, {
    automaticLayout: true,
    renderSideBySide: props.renderSideBySide,
    // The surrounding workbench already selects the layout for this viewport.
    useInlineViewWhenSpaceIsLimited: false,
    readOnly: true,
    minimap: { enabled: false },
    renderOverviewRuler: false,
    overviewRulerLanes: 0,
    overviewRulerBorder: false,
    scrollBeyondLastLine: false,
    fontSize: 13
  })
  render()
})

watch(
  () => [props.original, props.modified, editorLanguage.value],
  () => render()
)

watch(
  () => props.renderSideBySide,
  (sideBySide) => {
    diffEditor?.updateOptions({ renderSideBySide: sideBySide })
  }
)

onBeforeUnmount(() => {
  disposeModels()
  diffEditor?.dispose()
  diffEditor = null
})
</script>

<style scoped lang="less">
.rule-diff-editor {
  width: 100%;
  border: 1px solid var(--da-border-default);
  border-radius: var(--da-radius-md);
  overflow: hidden;
}
</style>
