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
fixture=$(mktemp -d)
trap 'rm -rf "$fixture"' EXIT
export fixture PATH="$fixture:$PATH"
export TEST_SHA
TEST_SHA=$(git rev-parse HEAD)
mkdir "$fixture/files" "$fixture/assets"
cat > "$fixture/gh" <<'MOCK'
#!/usr/bin/env bash
set -euo pipefail
case "$1 $2" in
  'api repos/apache/dubbo-admin/commits/v1.2.3') echo "$TEST_SHA" ;;
  'api --paginate')
    if [[ -f $fixture/draft ]]; then echo '[{"tag_name":"v1.2.3","id":123}]'; else echo '[]'; fi ;;
  'release create')
    [[ "$*" == *' --draft '* && "$*" == *" --target $TEST_SHA "* && ! -e $fixture/draft ]]
    echo true > "$fixture/draft" ;;
  'release view') echo 123 ;;
  'api repos/apache/dubbo-admin/releases/123')
    for f in "$fixture/assets/"*; do
      [[ -f $f ]] || continue
      jq -n --arg name "${f##*/}" --arg hash "$(shasum -a 256 "$f" | awk '{print $1}')" \
        '{name:$name, digest:("sha256:"+$hash), state:"uploaded"}'
    done | jq -s --argjson draft "$(cat "$fixture/draft")" --arg sha "$TEST_SHA" \
      '{draft:$draft,tag_name:"v1.2.3",target_commitish:$sha,assets:.}' ;;
  'release upload')
    [[ $3 == v1.2.3 && $4 == --repo && $5 == apache/dubbo-admin ]]
    shift 5
    for f in "$@"; do
      [[ ! -e $fixture/assets/${f##*/} ]]
      cp "$f" "$fixture/assets/"
    done ;;
  *) echo "Unexpected gh command: $*" >&2; exit 1 ;;
esac
MOCK
chmod +x "$fixture/gh"
(
  cd "$fixture/files"
  for arch in amd64 arm64; do
    echo "$arch" > "dubbo-platform-1.2.3-linux-$arch-linux-$arch.tar.gz"
    echo docker > "images-$arch.tar.gz"
  done
  echo helm > dubbo-admin-1.2.3.tgz
  echo source > apache-dubbo-admin-1.2.3-src.zip
  shasum -a 512 -- * > SHA512SUMS
)
export MANIFEST_SHA512
MANIFEST_SHA512=$(shasum -a 512 "$fixture/files/SHA512SUMS" | awk '{print $1}')
run_assets() { bash release/platform/github-assets.sh "$1" v1.2.3 "$TEST_SHA" "$fixture/files"; }
expect_rejection() {
  if run_assets "$1" >"$fixture/log" 2>&1; then
    echo "Unexpected success: $1" >&2
    exit 1
  fi
  grep -Fq "$2" "$fixture/log" || { cat "$fixture/log" >&2; exit 1; }
}

expect_rejection verify 'No draft'
run_assets draft
[[ $(find "$fixture/assets" -type f | wc -l) -eq 4 ]]
(cd "$fixture/assets" && shasum -a 512 -c checksums.sha512)
run_assets draft
rm "$fixture/assets/checksums.sha512"
expect_rejection verify 'Missing draft assets'
run_assets draft
run_assets verify
touch "$fixture/assets/images-amd64.tar.gz"
expect_rejection verify 'Unexpected or incomplete draft asset'
rm "$fixture/assets/images-amd64.tar.gz"
touch "$fixture/assets/dubbo-admin-1.2.3.tgz.asc"
run_assets verify
echo false > "$fixture/draft"
expect_rejection draft 'Expected a draft'
echo true > "$fixture/draft"
echo changed > "$fixture/assets/checksums.sha512"
expect_rejection draft 'Refusing to overwrite'
expect_rejection verify 'Refusing to overwrite'
echo different > "$fixture/files/dubbo-admin-1.2.3.tgz"
expect_rejection draft 'differs from candidate'
echo 'GitHub draft asset checks passed'
