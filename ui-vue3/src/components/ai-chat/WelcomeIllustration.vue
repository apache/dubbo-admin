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
  <svg viewBox="0 0 184 104" fill="none" aria-hidden="true">
    <defs>
      <linearGradient id="assistant-shell" x1="0" y1="0" x2=".6" y2="1">
        <stop stop-color="#43e3bf" />
        <stop offset="1" stop-color="#06947d" />
      </linearGradient>
      <linearGradient id="assistant-screen" x1="0" y1="0" x2="1" y2=".6">
        <stop stop-color="#20505c" />
        <stop offset="1" stop-color="#10333f" />
      </linearGradient>
    </defs>
    <ellipse cx="92" cy="95" rx="29" ry="3" fill="#d9f5ee" />
    <g stroke="#a5ddd2" stroke-width="1.5">
      <path d="M19 68h12l13-13h20M120 49h15l14-14h15" stroke-dasharray="3 3" />
      <circle cx="14" cy="68" r="3.5" fill="#d5f9ef" />
      <circle cx="168" cy="35" r="3.5" fill="#d5f9ef" />
    </g>
    <path d="M44 18q1 7 8 8-7 1-8 8-1-7-8-8 7-1 8-8Z" fill="#29bf9d" />
    <path d="M146 65q1 6 7 7-6 1-7 7-1-6-7-7 6-1 7-7Z" fill="#5dcebc" />
    <circle cx="129" cy="13" r="2.5" fill="#ffbf61" />
    <circle cx="38" cy="82" r="2" fill="#95b8fd" />
    <g transform="rotate(-6 92 53)">
      <path d="M92 28V14" stroke="#0ca789" stroke-width="3.5" />
      <circle cx="92" cy="12" r="6" fill="url(#assistant-shell)" />
      <circle cx="90" cy="10" r="1.8" fill="#a0f7e0" />
      <rect x="49" y="44" width="86" height="21" rx="8" fill="#088f79" />
      <rect x="55" y="25" width="74" height="58" rx="24" fill="url(#assistant-shell)" />
      <rect
        x="58"
        y="25"
        width="68"
        height="53"
        rx="22"
        fill="#f3fffb"
        stroke="#10b899"
        stroke-width="2.4"
      />
      <rect x="64" y="33" width="56" height="36" rx="16" fill="url(#assistant-screen)" />
      <path d="M70 47q1-9 12-9" stroke="#55838a" stroke-width="1.8" stroke-linecap="round" />
      <g stroke="#69ffce" stroke-width="5" stroke-linecap="round"><path d="M81 47v7m22-7v7" /></g>
      <path d="M89 57q3 3 6 0" stroke="#a4ffe3" stroke-width="2" stroke-linecap="round" />
      <path
        d="M70 80v8l13-7"
        fill="#079e83"
        stroke="#079e83"
        stroke-width="2"
        stroke-linejoin="round"
      />
    </g>
  </svg>
</template>
