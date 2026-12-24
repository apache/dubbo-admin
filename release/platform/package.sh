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

# Builds from the current working trees. Never pushes images or installs into a cluster.
set -euo pipefail
cd "$(dirname "$0")/../.."
sdk=${DUBBO_SDK_DIR:-"$PWD/../dubbo"}
arch=${TARGETARCH:-amd64}
prefix=${IMAGE_PREFIX:-dubbo-local}
version=$(awk '$1 == "Release" && $2 == "=" {gsub(/"/,"",$3); print $3}' pkg/installer/config.go)
istio=$(awk '$1 == "IstioVersion" && $2 == "=" {gsub(/"/,"",$3); print $3}' pkg/installer/config.go)
[[ -n $version && -n $istio && $prefix =~ ^[a-z0-9][a-z0-9._:/-]*[a-z0-9]$ && $arch =~ ^(amd64|arm64)$ ]] || exit 2
source release/platform/images.sh
dubbo_image_refs "$prefix" "$version"
host="$(go env GOHOSTOS)-$(go env GOHOSTARCH)"
cli_platform=${CLI_PLATFORM:-$host}
[[ "$cli_platform" =~ ^(darwin|linux)-(arm64|amd64)$ ]] || { echo "Unsupported CLI_PLATFORM: $cli_platform" >&2; exit 2; }
if [[ $cli_platform != "$host" && $cli_platform != linux-* ]]; then
    echo "Cross-building a CLI requires a Linux target for the container checks" >&2; exit 2
fi
name="dubbo-platform-$version-$cli_platform-linux-$arch"
dest=${OUTPUT_DIR:-"$PWD/bin/platform"}
mkdir -p "$dest"
dest=$(cd "$dest" && pwd)
work=$(mktemp -d "$dest/.bundle-XXXXXXXX")
trap 'rm -rf "$work"' EXIT
out="$work/$name"
mkdir -p "$out" "$work/runtime/tmp"
touch "$work/runtime/tmp/.keep"
chmod 755 "$work/runtime/tmp"
archive="istio-$istio-osx-arm64.tar.gz"
cp "${DUBBO_ISTIO_ARCHIVE:?Provide the official Istio chart archive}" "$out/$archive"
cp LICENSE NOTICE docs/examples/platform-multicluster.yaml docs/platform.md docs/oauth-providers.md "$out/"
cp release/platform/install.sh "$out/"
cp api/workload/v2/workload.proto "$out/"
cp api/workload/v2/README.md "$out/workload-v2.md"
cp api/workload/v2/testdata/{request,response}.{hex,textproto} "$out/"
cp charts/dubbo-admin/files/profiles.yaml "$out/profiles.yaml"
cp docs/examples/{platform-dev-zookeeper,platform-production,platform-observability}.yaml "$out/"
bash -n "$out/install.sh"
cp -R charts/dubbo-admin "$work/chart"
sed "s|^  repository: .*|  repository: $prefix|" charts/dubbo-admin/values.yaml > "$work/chart/values.yaml"
helm lint --strict "$work/chart"
helm package "$work/chart" --version "$version" --app-version "$version" --destination "$out"
chart="$out/dubbo-admin-$version.tgz"
helm template dubbo-admin "$chart" -n dubbo-system --include-crds > "$work/chart.yaml"
check_platform_images() {
    grep -Fq "$admin_image" "$1"
    grep -Fq "$controller_image" "$1"
    grep -F -A1 -- '- -agent-image' "$1" | grep -Fq "$agent_image"
}
check_platform_images "$work/chart.yaml"
[[ $(grep -c '^kind: CustomResourceDefinition$' "$work/chart.yaml") == 3 ]]
if [[ ${SKIP_UI_BUILD:-0} != 1 ]]; then
    (cd ui-vue3 && yarn install --frozen-lockfile && node_modules/.bin/vite build)
fi
test -s ui-vue3/dist/admin/index.html
mkdir -p app/dubbo-ui/dist/admin
# Do not embed stale Vite chunks or unrelated build files.
rsync -a --delete ui-vue3/dist/admin/ app/dubbo-ui/dist/admin/
pkg=github.com/apache/dubbo-admin/pkg
revision() {
    local head
    head=$(git -C "$1" rev-parse HEAD)
    if [[ -n $(git -C "$1" status --porcelain --untracked-files=normal) ]]; then head="$head-dirty"; fi
    printf '%s' "$head"
}
commit=$(revision .)
date_utc=$(git log -1 --format=%cs)
flags="-s -w -X $pkg/version.version=$version -X $pkg/version.gitTag=$version -X $pkg/version.gitCommit=$commit -X $pkg/version.buildDate=$date_utc -X $pkg/installer.imagePrefix=$prefix"
build() {
    CGO_ENABLED=0 go build -mod=readonly -trimpath -ldflags "$flags" -o "$1" "./app/$2"
}
# Test the CLI that ships in the archive, including cross-built Linux releases.
GOOS="${cli_platform%-*}" GOARCH="${cli_platform#*-}" build "$out/dubbo-admin" dubbo-admin
run_bundle() {
    local command=$1
    shift
    if [[ "$cli_platform" == "$host" ]]; then
        (cd "$out" && "./$command" "$@")
    else
        docker run --rm --network none --platform "${cli_platform/-//}" \
            -v "$work:/check:ro" -w "/check/$name" "${CLI_TEST_IMAGE:-debian:bookworm-slim}" "./$command" "$@"
    fi
}
run_bundle dubbo-admin profile list
run_bundle dubbo-admin profile dump demo > "$work/demo.yaml"
run_bundle dubbo-admin install -f ../demo.yaml --dry-run > "$work/demo-preview.yaml"
helm template dubbo-admin "$chart" -n dubbo-system --set profile=demo > "$work/helm-demo.yaml"
for component in zookeeper prometheus grafana jaeger; do
    ref=$(awk -v key="$component:" '$1==key && $2!="" {print $2;exit}' "$work/demo.yaml")
    [[ -n $ref ]] || exit 1
    grep -Fq "$ref" "$work/helm-demo.yaml"
    grep -Fq "$ref" "$work/demo-preview.yaml"
done
run_bundle dubbo-admin install -f platform-dev-zookeeper.yaml --dry-run > "$work/zk-preview.yaml"
helm template dubbo-admin "$chart" -n dubbo-system -f "$out/platform-dev-zookeeper.yaml" > "$work/helm-zk.yaml"
for manifest in "$work/zk-preview.yaml" "$work/helm-zk.yaml"; do
    grep -Fq -- '- -zookeeper' "$manifest"
    grep -Fq -- '- -metadata-center' "$manifest"
    grep -Fq 'dubbo-zookeeper.dubbo-system.svc:2181' "$manifest"
done
run_bundle dubbo-admin install --dry-run > "$work/preview.yaml"
grep -Fq -- '- -metadata-center' "$work/preview.yaml"
grep -Fq -- '- -metadata-center' "$work/chart.yaml"
run_bundle dubbo-admin install --set metadataCenter.mode=disabled --dry-run > "$work/direct.yaml"
if grep -Fq -- '- -metadata-center' "$work/direct.yaml"; then exit 1; fi
check_platform_images "$work/preview.yaml"
if [[ "$cli_platform" == "$host" ]]; then
    DUBBO_ADMIN_BINARY="$out/dubbo-admin" go test -mod=readonly -count=1 -run '^TestStandaloneConsole$' ./pkg/installer
else
    CGO_ENABLED=0 GOOS=linux GOARCH="${cli_platform#*-}" go test -mod=readonly -c -o "$work/installer.test" ./pkg/installer
    docker run --rm --network none --platform "${cli_platform/-//}" -v "$work:/check:ro" \
        -e DUBBO_ADMIN_BINARY="/check/$name/dubbo-admin" "${CLI_TEST_IMAGE:-debian:bookworm-slim}" \
        /check/installer.test -test.run '^TestStandaloneConsole$'
fi
printf 'dubbo-admin %s\nistio %s\n' "$commit" "$istio" > "$out/VERSIONS"
if [[ ${CLI_ONLY:-0} != 1 ]]; then
    cmp "$out/workload.proto" "$sdk/dubbo-xds/src/main/proto/workload.proto"
    for fixture in request response; do
        cmp "$out/$fixture.hex" "$sdk/dubbo-xds/src/test/resources/workload/v2/$fixture.hex"
    done
    probe="$sdk/dubbo-test/xds"
    if [[ ${SKIP_SDK_BUILD:-0} != 1 ]]; then
        (cd "$sdk" && mvn -Pxds-native-test,xds-test-metadata-centers -pl dubbo-test/xds clean &&
            mvn -Pxds-native-test,xds-test-metadata-centers -pl dubbo-xds,dubbo-test/xds -am -DskipTests -Dspotless.skip=true package)
    fi
    printf 'dubbo %s\n' "$(revision "$sdk")" >> "$out/VERSIONS"
    for module in dubbo-config-api dubbo-rpc-dubbo dubbo-metadata-report-nacos dubbo-metadata-report-zookeeper; do
        compgen -G "$probe/target/lib/$module-[0-9]*.jar" >/dev/null || {
            echo "Rebuild the probe with xds-test-metadata-centers (missing $module)" >&2
            exit 1
        }
    done
    # Verify the probe carries the exact SDK built from the same checkout.
    sdkJars=("$probe"/target/lib/dubbo-xds-[0-9]*.jar)
    [[ ${#sdkJars[@]} == 1 && -f ${sdkJars[0]} ]] || exit 1
    cmp "$sdk/dubbo-xds/target/$(basename "${sdkJars[0]}")" "${sdkJars[0]}"
    printf 'sdk %s %s\n' "$(basename "${sdkJars[0]}")" "$(shasum -a 256 "${sdkJars[0]}" | awk '{print $1}')" >> "$out/VERSIONS"
    sed -E "s|apache/dubbo-demo:xds-probe-[^ ]+|$probe_image|g" docs/examples/platform-demo.yaml > "$out/platform-demo.yaml"
    [[ $(grep -Fc "image: $probe_image" "$out/platform-demo.yaml") == 3 ]] || exit 1
    cp release/platform/verify-demo.sh "$out/"
    bash -n "$out/verify-demo.sh"
    # Trust public HTTPS providers from the otherwise empty Admin image.
    ca=${ADMIN_CA_BUNDLE:-/etc/ssl/certs/ca-certificates.crt}
    if [[ -z ${ADMIN_CA_BUNDLE:-} && ! -s $ca ]]; then ca=/etc/ssl/cert.pem; fi
    [[ -s $ca ]] && grep -q 'BEGIN CERTIFICATE' "$ca" && ! grep -q 'PRIVATE KEY' "$ca" || {
        echo "Set ADMIN_CA_BUNDLE to the public CA certificates for Admin" >&2; exit 2;
    }
    awk '/^-----BEGIN CERTIFICATE-----/{copy=1} copy{print} /^-----END CERTIFICATE-----/{copy=0}' "$ca" > "$work/runtime/ca-certificates.crt"
    test -s "$work/runtime/ca-certificates.crt"
    build_runtime() {
        local part=$1 ref=$2
        GOOS=linux GOARCH="$arch" build "$work/runtime/dubbo-$part" "dubbo-$part"
        docker build --platform "linux/$arch" --target "$part" -f release/platform/Dockerfile \
            -t "$ref" "$work/runtime"
    }
    build_runtime admin "$admin_image"
    build_runtime controller "$controller_image"
    build_runtime agent "$agent_image"
    docker run --rm --platform "linux/$arch" --network none "$agent_image" -h
    mkdir -p "$work/probe/target"
    cp -R "$probe/target/lib" "$work/probe/target/"
    cp "$probe"/target/dubbo-xds-native-test-app-*.jar "$work/probe/target/"
    docker build --platform "linux/$arch" -f "$probe/Dockerfile.probe" --build-arg "JRE_IMAGE=${JRE_IMAGE:-eclipse-temurin:17-jre}" \
        -t "$probe_image" "$work/probe"
    docker run --rm --platform "linux/$arch" --network none "$admin_image" version
    images=("${dubbo_images[@]}"
            "docker.io/istio/pilot:$istio" "docker.io/istio/proxyv2:$istio")
    for component in nacos zookeeper prometheus grafana jaeger; do
        ref=$(awk -v key="$component:" '$1==key && $2!="" {print $2;exit}' "$work/demo.yaml")
        [[ -n $ref ]] || exit 1
        images+=("$ref")
    done
    printf '%s\n' "${images[@]}" > "$out/IMAGES"
    # Image IDs identify the local build, not remote registry digests.
    recorded=("${dubbo_images[@]}")
    if [[ ${OFFLINE:-0} == 1 ]]; then recorded=("${images[@]}"); fi
    for ref in "${recorded[@]}"; do
        id=$(docker image inspect --format '{{.Id}}' "$ref")
        [[ "$id" =~ ^sha256:[0-9a-f]{64}$ ]] || exit 1
        printf '%s %s\n' "$id" "$ref" >> "$out/IMAGE-IDS"
    done
    if [[ ${OFFLINE:-0} == 1 ]]; then
        if docker image save --help | grep -q -- '--platform'; then
            docker image save --platform "linux/$arch" -o "$out/images.tar" "${images[@]}"
        else
            for ref in "${images[@]}"; do
                [[ "$(docker image inspect --format '{{.Os}}/{{.Architecture}}' "$ref")" == "linux/$arch" ]] || {
                    echo "Missing image for linux/$arch: $ref" >&2; exit 1;
                }
            done
            docker image save -o "$out/images.tar" "${images[@]}"
        fi
    fi
elif [[ ${OFFLINE:-0} == 1 ]]; then
    echo 'OFFLINE requires a full build' >&2; exit 2
fi
(
    cd "$out"
    shasum -a 256 ./* > SHA256SUMS
    shasum -a 256 -c SHA256SUMS
    if [[ -n ${SIGNING_KEY:-} ]]; then
        gpg --batch --local-user "$SIGNING_KEY" --armor --detach-sign SHA256SUMS
        gpg --verify SHA256SUMS.asc SHA256SUMS
    fi
)
COPYFILE_DISABLE=1 tar -czf "$work/$name.tar.gz" -C "$work" "$name"
run_bundle install.sh --profile kubernetes --dry-run > "$work/kubernetes.yaml"
mv "$work/$name.tar.gz" "$dest/"
(cd "$dest" && shasum -a 256 "$name.tar.gz" > "$name.tar.gz.sha256")
echo "Created $dest/$name.tar.gz"
