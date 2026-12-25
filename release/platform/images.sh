#!/usr/bin/env bash
# Licensed to the Apache Software Foundation (ASF) under one
# or more contributor license agreements. See the NOTICE file
# distributed with this work for additional information
# regarding copyright ownership. The ASF licenses this file
# to you under the Apache License, Version 2.0 (the
# "License"); you may not use this file except in compliance
# with the License. You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing,
# software distributed under the License is distributed on an
# "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
# KIND, either express or implied. See the License for the
# specific language governing permissions and limitations
# under the License.

# All four references must agree across the bundle, candidate archives and Docker Hub.
dubbo_image_refs() {
    local prefix=$1 version=$2
    admin_image="$prefix/dubbo-admin:$version"
    controller_image="$prefix/dubbo-control-plane:$version"
    agent_image="$prefix/dubbo-agent:$version"
    probe_image="$prefix/dubbo-demo:xds-probe-$version"
    dubbo_images=("$admin_image" "$controller_image" "$agent_image" "$probe_image")
}
