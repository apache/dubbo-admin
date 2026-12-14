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
version=$(awk '$1 == "Release" && $2 == "=" {gsub(/"/,"",$3); print $3}' pkg/installer/config.go)
chart=charts/dubbo-admin/Chart.yaml
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[a-zA-Z0-9.-]+)?$ ]]
for key in version appVersion; do
  [[ $(awk -v key="$key:" '$1 == key {gsub(/"/,"",$2); print $2}' "$chart") == "$version" ]] || {
    echo "Align $key with installer Release ($version)" >&2; exit 1
  }
done
if [[ ${GITHUB_REF_TYPE:-} == tag ]]; then
  [[ $GITHUB_REF_NAME == "v$version" && $version != *-dev* && $version != *SNAPSHOT* ]] || exit 1
fi

components=(dubbo-admin dubbo-controller dubbo-xds-probe)
out=bin/release
case ${1:-build} in
  build)
    arch=${TARGETARCH:-$(go env GOHOSTARCH)}
    [[ $arch == amd64 || $arch == arm64 ]]
    export TARGETARCH="$arch" CLI_PLATFORM="linux-$arch" CLI_ONLY=0 OFFLINE=0
    export IMAGE_PREFIX=${IMAGE_PREFIX:-dubbo-local/rehearsal}
    export JRE_IMAGE=${JRE_IMAGE:-eclipse-temurin:21-jre-jammy}
    export OUTPUT_DIR="$PWD/bin/release-$arch"
    mkdir -p bin
    mkdir "$OUTPUT_DIR"
    if [[ -z ${DUBBO_ISTIO_ARCHIVE:-} ]]; then
      istio=$(awk '$1 == "IstioVersion" && $2 == "=" {gsub(/"/,"",$3); print $3}' pkg/installer/config.go)
      export DUBBO_ISTIO_ARCHIVE="$PWD/bin/istio-$istio-osx-arm64.tar.gz"
      curl -fsSL --retry 3 -o "$DUBBO_ISTIO_ARCHIVE" "https://github.com/istio/istio/releases/download/$istio/istio-$istio-osx-arm64.tar.gz"
    fi
    if [[ ${GITHUB_REF_TYPE:-} == tag ]]; then
      [[ $IMAGE_PREFIX == apache ]]
      grep -Eq '<revision>[0-9]+\.[0-9]+\.[0-9]+(-[a-zA-Z0-9.]+)?</revision>' "$DUBBO_SDK_DIR/pom.xml"
      if grep -q '<revision>.*SNAPSHOT' "$DUBBO_SDK_DIR/pom.xml"; then exit 1; fi
    fi
    release/platform/package.sh
    images=()
    for part in "${components[@]}"; do
      ref="$IMAGE_PREFIX/$part:$version"
      [[ $(docker image inspect --format '{{.Os}}/{{.Architecture}}' "$ref") == "linux/$arch" ]]
      images+=("$ref")
    done
    docker image save "${images[@]}" | gzip -1 > "$OUTPUT_DIR/images-$arch.tar.gz"
    (cd "$OUTPUT_DIR" && shasum -a 256 -c ./*.sha256)
    ;;
  assemble)
    [[ ${SDK_COMMIT:-} =~ ^[a-f0-9]{40}$ ]]
    admin=$(git rev-parse HEAD)
    # Local rehearsals may include uncommitted changes. CI must use clean inputs.
    if [[ -z ${GITHUB_ACTIONS:-} ]]; then
      if [[ -n $(git status --porcelain) ]]; then admin="$admin-dirty"; fi
      if [[ -n $(git -C "${DUBBO_SDK_DIR:-../dubbo}" status --porcelain) ]]; then SDK_COMMIT="$SDK_COMMIT-dirty"; fi
    fi
    mkdir "$out"
    for arch in amd64 arm64; do
      bundle="dubbo-platform-$version-linux-$arch-linux-$arch"
      test -s "$out-$arch/images-$arch.tar.gz"
      cp "$out-$arch/$bundle.tar.gz" "$out-$arch/images-$arch.tar.gz" "$out/"
      versions=$(tar -xOzf "$out/$bundle.tar.gz" "$bundle/VERSIONS")
      grep -Fx "dubbo $SDK_COMMIT" <<< "$versions"
      grep -Fx "dubbo-admin $admin" <<< "$versions"
    done
    tar -xOzf "$out/$bundle.tar.gz" "$bundle/dubbo-admin-$version.tgz" > "$out/dubbo-admin-$version.tgz"
    git archive --format=zip --prefix="apache-dubbo-admin-$version/" -o "$out/apache-dubbo-admin-$version-src.zip" HEAD
    (cd "$out" && LC_ALL=C bash -c 'shasum -a 512 -- * > SHA512SUMS')
    ;;
  *) echo "Usage: bash release/platform/release.sh [build|assemble]" >&2; exit 2 ;;
esac
