#!/usr/bin/env bash
# Licensed to the Apache Software Foundation (ASF) under one or more
# contributor license agreements. See the NOTICE file distributed with
# this work for additional information regarding copyright ownership.
# The ASF licenses this file to You under the Apache License, Version 2.0
# (the "License"); you may not use this file except in compliance with
# the License. You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# Exercise an installed demo on either a Helm or CLI installation without modifying it.
set -euo pipefail
namespace=${1:-dubbo-apps}
if (( $# > 1 )); then echo 'Usage: verify-demo.sh [namespace]' >&2; exit 2; fi
kubectl config current-context
for app in inventory-v1 inventory-v2 order-v1; do
    kubectl -n "$namespace" rollout status "deployment/$app" --timeout=5m
done
# A successful readiness probe may be older than the current rollout. Require
# a new confirmation from a real unary call after checking rollout status.
start=$(date -u +%Y-%m-%dT%H:%M:%SZ)
for ((i=0; i<60; i++)); do
    logs=$(kubectl -n "$namespace" logs deployment/order-v1 -c order --since-time="$start" --tail=100 --request-timeout=10s)
    if grep -E '^Verified reservations for demo = [1-9][0-9]*$' <<<"$logs"; then
        exit 0
    fi
    sleep 2
done
echo "No successful order-to-inventory batch in $namespace. Inspect order logs and the Admin service binding." >&2
exit 1
