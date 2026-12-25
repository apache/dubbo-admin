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

# Only the separate, vote-gated workflow step may make a release public.
set -euo pipefail
die() { echo "$*" >&2; exit 1; }
[[ $# == 4 ]] || die "Usage: $0 draft|verify TAG COMMIT CANDIDATE_DIR"
mode=$1 tag=$2 commit=$3
repo=apache/dubbo-admin
[[ $mode == draft || $mode == verify ]] || die "Expected draft or verify"
[[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[a-zA-Z0-9.-]+)?$ ]] || die "Invalid release tag"
[[ $commit =~ ^[a-f0-9]{40}$ && ${MANIFEST_SHA512:-} =~ ^[a-f0-9]{128}$ ]] || die "Missing commit or manifest digest"
version=${tag#v}
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
git show "$commit:RELEASE_NOTES.md" > "$work/notes.md"
cd "$4"
echo "$MANIFEST_SHA512  SHA512SUMS" | shasum -a 512 -c -

# Keep Docker archives and ASF source distribution files out of GitHub Releases.
assets=("dubbo-platform-$version-linux-amd64-linux-amd64.tar.gz"
        "dubbo-platform-$version-linux-arm64-linux-arm64.tar.gz"
        "dubbo-admin-$version.tgz")
shasum -a 512 "${assets[@]}" > "$work/checksums.sha512"
while IFS= read -r line; do
  grep -Fxq -- "$line" SHA512SUMS || die "Asset differs from candidate: ${line#*  }"
done < "$work/checksums.sha512"
assets+=("$work/checksums.sha512")

[[ $(gh api "repos/$repo/commits/$tag" --jq .sha) == "$commit" ]] || die "Tag does not match candidate"
# The by-tag REST endpoint omits drafts. A failed lookup must never create a second release.
release_id=$(gh api --paginate "repos/$repo/releases?per_page=100" |
  jq -sr --arg tag "$tag" '[.[][] | select(.tag_name == $tag)] |
    if length > 1 then error("Multiple releases for tag") else .[0].id // empty end')
if [[ -z $release_id ]]; then
  [[ $mode == draft ]] || die "No draft for $tag"
  flags=(--draft --verify-tag --target "$commit" --title "Apache Dubbo Admin $version" --notes-file "$work/notes.md")
  if [[ $version == *-* ]]; then flags+=(--prerelease); fi
  gh release create "$tag" --repo "$repo" "${flags[@]}"
  release_id=$(gh release view "$tag" --repo "$repo" --json databaseId --jq .databaseId)
fi
[[ $release_id =~ ^[0-9]+$ ]] || die "Invalid release ID"

check_assets() {
  local release file name digest remote
  release=$(gh api "repos/$repo/releases/$release_id")
  jq -e --arg tag "$tag" --arg sha "$commit" \
    '.draft and .tag_name == $tag and .target_commitish == $sha' <<< "$release" >/dev/null ||
    die "Expected a draft for $tag at $commit"
  missing=()
  for file in "${assets[@]}"; do
    name=${file##*/}
    digest=sha256:$(shasum -a 256 "$file" | awk '{print $1}')
    remote=$(jq -r --arg name "$name" '.assets[] | select(.name == $name) |
      if .state == "uploaded" then .digest // "unknown" else .state end' <<< "$release")
    if [[ -z $remote ]]; then
      missing+=("$file")
    elif [[ $remote != "$digest" ]]; then
      die "Refusing to overwrite $name on $tag"
    fi
  done
  # A release manager may also have attached detached signatures.
  if [[ $mode == verify ]]; then
    jq -e --args '(.assets | all(.state == "uploaded" and
      (.name | sub("\\.asc$"; "") | IN($ARGS.positional[]))))' \
      "${assets[@]##*/}" <<< "$release" >/dev/null || die "Unexpected or incomplete draft asset"
  fi
}

check_assets
if (( ${#missing[@]} )); then
  [[ $mode == draft ]] || die "Missing draft assets: ${missing[*]}"
  gh release upload "$tag" --repo "$repo" "${missing[@]}"
  check_assets
  (( ${#missing[@]} == 0 )) || die "Upload incomplete for $tag"
fi
echo "Verified four GitHub release assets on draft $tag"
