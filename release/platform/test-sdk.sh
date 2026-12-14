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
set -eu
cd "$(dirname "$0")/../.."
probe="${DUBBO_SDK_DIR:-"$PWD/../dubbo"}/dubbo-test/xds/target"
set -- "$probe"/dubbo-xds-native-test-app-*.jar
[[ $# == 1 && -s $1 && -d $probe/lib ]] || {
    echo 'Build the matching probe first with the xds-native-test profile.' >&2
    exit 1
}
image="${JRE_IMAGE:-eclipse-temurin:17-jre}"
arch=${TARGETARCH:-$(docker image inspect "$image" --format '{{.Architecture}}')}
arch=${arch:-amd64}
[[ $arch == amd64 || $arch == arm64 ]] || exit 2
mkdir -p bin/platform
binary="$PWD/bin/platform/managed-$arch.test"
CGO_ENABLED=0 GOARCH="$arch" GOOS=linux go test -mod=readonly -c -o "$binary" ./pkg/controlplane/controller
network=none
zookeeper=${DUBBO_DISPOSABLE_ZOOKEEPER:-0}
center=""
auth=()
if [[ ${DUBBO_TEST_NACOS_AUTH:-0} == 1 ]]; then
    [[ ${DUBBO_TEST_REPORT:-} == nacos ]] || { echo "DUBBO_TEST_NACOS_AUTH requires DUBBO_TEST_REPORT=nacos" >&2; exit 2; }
    auth=(-e NACOS_AUTH_ENABLE=true -e NACOS_AUTH_TOKEN="$(openssl rand -base64 48)" \
        -e NACOS_AUTH_IDENTITY_KEY=disposable -e NACOS_AUTH_IDENTITY_VALUE="$(openssl rand -hex 24)")
fi
case "${DUBBO_TEST_REPORT:-}" in
    "") ;;
    zookeeper)
        zookeeper=1
        center=zookeeper://127.0.0.1:2181
        ;;
    nacos)
        [[ $zookeeper == 0 ]] || { echo "Select a single disposable backend" >&2; exit 2; }
        center=nacos://127.0.0.1:8848
        ;;
    *) echo "DUBBO_TEST_REPORT must be nacos or zookeeper" >&2; exit 2 ;;
esac
if [[ -n $center ]] && ! compgen -G "$probe/lib/dubbo-metadata-report-$DUBBO_TEST_REPORT-*.jar" >/dev/null; then
    echo "Rebuild the matching probe using -Pxds-native-test,xds-test-metadata-centers" >&2
    exit 2
fi
# Keep the probe outside lib/ so its manifest cannot re-add excluded jars.
# Exercise only the selected SDK adapter, even when testing the full distribution.
classpath=/app/probe.jar
if [[ ${DUBBO_TEST_MISSING_CLIENT:-0} == 1 ]]; then
    [[ -z $center ]] && compgen -G "$probe/lib/dubbo-metadata-report-nacos-*.jar" >/dev/null || {
        echo "DUBBO_TEST_MISSING_CLIENT requires a full probe and no DUBBO_TEST_REPORT" >&2
        exit 2
    }
fi
for jar in "$probe"/lib/*.jar; do
    name=${jar##*/}
    case "$name" in
        dubbo-metadata-report-nacos-*) [[ ${DUBBO_TEST_MISSING_CLIENT:-0} == 1 || $center == nacos:* ]] || continue ;;
        dubbo-metadata-report-*) [[ "$name" == "dubbo-metadata-report-${DUBBO_TEST_REPORT:-none}-"* ]] || continue ;;
        *-nacos-*|nacos-*) [[ $center == nacos:* ]] || continue ;;
        *-zookeeper-*|zookeeper-*|curator-*) [[ $center == zookeeper:* ]] || continue ;;
    esac
    classpath="$classpath:/probe/lib/$name"
done
if [[ $zookeeper == 1 ]]; then
    id=$(docker run --pull=never --rm -d --network none -e ZOO_ADMINSERVER_ENABLED=false "${DUBBO_ZK_TEST_IMAGE:-zookeeper:3.9.5}")
elif [[ -n $center ]]; then
    id=$(docker run --pull=never --rm -d --network none -e MODE=standalone -e JVM_XMS=256m -e JVM_XMX=512m \
        ${auth[@]+"${auth[@]}"} -e NACOS_SERVER_IP=127.0.0.1 "${DUBBO_NACOS_TEST_IMAGE:-nacos/nacos-server:v2.5.2}")
fi
if [[ $zookeeper == 1 || -n $center ]]; then
    trap 'docker stop --time 5 "$id" >/dev/null' EXIT
    network="container:$id"
    if [[ $center == nacos:* ]]; then
        for ((i=0; i<60; i++)); do
            if docker exec "$id" curl -fsS http://127.0.0.1:8848/nacos/v1/console/health/readiness >/dev/null 2>&1; then break; fi
            sleep 1
        done
        [[ $i -lt 60 ]] || { echo "Disposable Nacos did not become ready" >&2; exit 1; }
        if [[ ${DUBBO_TEST_NACOS_AUTH:-0} == 1 ]]; then
            docker exec "$id" curl -fsS -X POST http://127.0.0.1:8848/nacos/v1/auth/users/admin -d password=disposable >/dev/null
            docker exec "$id" curl -fsS -X POST http://127.0.0.1:8848/nacos/v1/auth/login -d username=nacos -d password=disposable | grep -q accessToken
        fi
    fi
fi
docker run --rm --pull=never --platform "linux/$arch" --network "$network" --user 65532:65532 -e DUBBO_TEST_LEGACY_AGENT -e DUBBO_TEST_MISSING_CLIENT -e DUBBO_TEST_KUBERNETES_SOURCE -e DUBBO_TEST_NACOS_AUTH -e DUBBO_DISPOSABLE_ZOOKEEPER="$zookeeper" -e DUBBO_TEST_METADATA_CENTER="$center" \
  -v "$binary:/managed.test:ro" -v "$probe/lib:/probe/lib:ro" -v "$1:/app/probe.jar:ro" \
  -e "DUBBO_PROBE_CLASSPATH=$classpath" "$image" \
  /managed.test -test.run "^TestLinuxManagedApplications\$/${DUBBO_STARTUP_TEST:-.*}" -test.timeout 350s -test.v
