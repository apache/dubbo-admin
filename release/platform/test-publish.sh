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

# Exercise the tag and manifest mapping with a local Docker stub.
set -euo pipefail
cd "$(dirname "$0")/../.."
fixture=$(mktemp -d)
trap 'rm -rf "$fixture"' EXIT
export fixture PATH="$fixture:$PATH" GITHUB_STEP_SUMMARY="$fixture/summary"
export GITHUB_ACTIONS=true GITHUB_REPOSITORY=apache/dubbo-admin GITHUB_REF_TYPE=tag GITHUB_EVENT_NAME=workflow_dispatch
version=$(awk '$1 == "Release" && $2 == "=" {gsub(/"/,"",$3); print $3}' pkg/installer/config.go)
export GITHUB_REF="refs/tags/v$version"
cat > "$fixture/docker" <<'MOCK'
#!/usr/bin/env bash
set -euo pipefail
echo "$*" >> "$fixture/calls"
case "$1 $2" in
    'load -i') basename "$3" | sed -E 's/^images-(amd64|arm64).tar.gz$/linux\/\1/' > "$fixture/platform" ;;
    'image inspect') cat "$fixture/platform" ;;
    'tag '*|'push '*) ;;
    'buildx imagetools')
        case $3 in
            create) echo "$5" >> "$fixture/published" ;;
            inspect)
                [[ $4 == "$EXISTING" ]] || grep -Fxq "$4" "$fixture/published" || { echo 'manifest unknown' >&2; exit 1; }
                ;;
            *) exit 1 ;;
        esac ;;
    *) exit 1 ;;
esac
MOCK
chmod +x "$fixture/docker"
touch "$fixture/published"
# A conflict on the last repository must fail before the first push.
if EXISTING="apache/dubbo-demo:xds-probe-$version" bash release/platform/publish.sh > "$fixture/log" 2>&1; then
    exit 1
fi
grep -Fq 'already exists' "$fixture/log"
if grep -q '^push ' "$fixture/calls"; then exit 1; fi
: > "$fixture/calls"
EXISTING='' bash release/platform/publish.sh
for ref in "apache/dubbo-admin:$version" "apache/dubbo-control-plane:$version" \
           "apache/dubbo-agent:$version" "apache/dubbo-demo:xds-probe-$version"; do
    for arch in amd64 arm64; do
        grep -Fxq "tag $ref $ref-$arch" "$fixture/calls"
        grep -Fxq "push $ref-$arch" "$fixture/calls"
    done
    grep -Fxq "buildx imagetools create -t $ref $ref-amd64 $ref-arm64" "$fixture/calls"
done
[[ $(grep -c '^push ' "$fixture/calls") -eq 8 && $(wc -l < "$fixture/published") -eq 4 ]]
echo 'Verified four multi-platform image references'
