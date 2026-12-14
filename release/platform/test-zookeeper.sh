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
: "${DUBBO_ZK_TEST_IMAGE:=zookeeper:3.9.5}"
arch=${TARGETARCH:-$(docker image inspect "$DUBBO_ZK_TEST_IMAGE" --format '{{.Architecture}}')}
arch=${arch:-amd64}
[[ $arch == amd64 || $arch == arm64 ]] || exit 2
export GOOS=linux GOARCH="$arch" CGO_ENABLED=0
dir="$PWD/bin/platform/zk-linux-$arch"
mkdir -p "$dir"
go test -mod=readonly -c -o "$dir/installer.test" ./pkg/installer
go test -mod=readonly -c -o "$dir/controller.test" ./pkg/controlplane/controller
go build -mod=readonly -ldflags "-s -w" -o "$dir/dubbo-admin" ./app/dubbo-admin
# Both test processes share loopback with a new temporary registry. There are
# no published ports, host credentials, kubeconfig mounts or external networks.
# Execute the bootstrap from the chart in an isolated, disposable server.
helm template dubbo-admin charts/dubbo-admin -n dubbo-system --set profile=demo \
  --show-only templates/platform.yaml | awk '/^                    for i in [{]1[.][.]60[}]/ {p=1} p{sub(/^                    /,""); print} /zkCli.sh -server/ {exit}' > "$dir/bootstrap.sh"
grep -q zkCli.sh "$dir/bootstrap.sh"
id=$(docker run --platform "linux/$arch" --pull=never --rm --network none -d \
    -e ZOO_ADMINSERVER_ENABLED=false -v "$dir:/probe:ro" "$DUBBO_ZK_TEST_IMAGE")
trap 'docker stop --time 5 "$id" >/dev/null' EXIT
docker exec "$id" bash -e /probe/bootstrap.sh > "$dir/init.log" 2>&1
docker exec -u 65532:65532 -w /tmp -e HOME=/tmp -e DUBBO_DISPOSABLE_ZOOKEEPER=1 \
    -e DUBBO_ADMIN_BINARY=/probe/dubbo-admin "$id" /probe/installer.test \
    -test.v -test.run '^TestPackagedConsoleWithZooKeeper$' -test.timeout 160s
docker exec -u 65532:65532 -w /tmp -e HOME=/tmp -e DUBBO_DISPOSABLE_ZOOKEEPER=1 \
    "$id" /probe/controller.test -test.v -test.run '^TestManagedZooKeeperIntegration$' -test.timeout 90s
