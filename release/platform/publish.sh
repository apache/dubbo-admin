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

set -euo pipefail
cd "$(dirname "$0")/../.."
[[ ${GITHUB_ACTIONS:-} == true && ${GITHUB_REPOSITORY:-} == apache/dubbo-admin &&
   ${GITHUB_REF_TYPE:-} == tag && ${GITHUB_EVENT_NAME:-} == workflow_dispatch ]]
version=$(awk '$1 == "Release" && $2 == "=" {gsub(/"/,"",$3); print $3}' pkg/installer/config.go)
[[ $GITHUB_REF == "refs/tags/v$version" && $version != *-dev* && $version != *SNAPSHOT* ]]
components=(dubbo-admin dubbo-controller dubbo-xds-probe)
cd bin/release
assets=(dubbo-platform-*.tar.gz "dubbo-admin-$version.tgz")
[[ ${#assets[@]} == 3 ]]
shasum -a 512 "${assets[@]}" > checksums.sha512
for arch in amd64 arm64; do
  docker load -i "images-$arch.tar.gz"
  for part in "${components[@]}"; do
    ref="apache/$part:$version"
    [[ $(docker image inspect --format '{{.Os}}/{{.Architecture}}' "$ref") == "linux/$arch" ]]
    docker tag "$ref" "$ref-$arch"
  done
done
# Check all public version tags before pushing the first image.
for part in "${components[@]}"; do
  ref="apache/$part:$version"
  if result=$(docker buildx imagetools inspect "$ref" 2>&1); then
    echo "$ref already exists" >&2; exit 1
  fi
  [[ $result == *"not found"* || $result == *"manifest unknown"* ]] || { echo "$result" >&2; exit 1; }
done
for part in "${components[@]}"; do
  ref="apache/$part:$version"
  docker push "$ref-amd64"
  docker push "$ref-arm64"
  docker buildx imagetools create -t "$ref" "$ref-amd64" "$ref-arm64"
  docker buildx imagetools inspect "$ref" | tee -a "$GITHUB_STEP_SUMMARY"
done
if gh release view "v$version" >/dev/null 2>&1; then
  gh release upload "v$version" "${assets[@]}" checksums.sha512
else
  flags=(--verify-tag --generate-notes)
  if [[ $version == *-* ]]; then flags+=(--prerelease); fi
  gh release create "v$version" "${flags[@]}" "${assets[@]}" checksums.sha512
fi
