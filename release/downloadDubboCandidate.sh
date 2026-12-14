#!/bin/sh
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

# Download a published Linux platform bundle from this repository.
set -eu
case ${TARGET_OS:-$(uname -s)} in
  Linux|linux) ;;
  *) echo 'Select TARGET_OS=linux and TARGET_ARCH=amd64 or arm64 for the target host.' >&2; exit 1 ;;
esac
case ${TARGET_ARCH:-$(uname -m)} in
  amd64|x86_64) arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
  *) echo 'Unsupported architecture' >&2; exit 1 ;;
esac

releases=https://github.com/apache/dubbo-admin/releases
tag=${DUBBO_VERSION:-}
if [ -z "$tag" ]; then
  url=$(curl -fsSL --retry 3 -o /dev/null -w '%{url_effective}' "$releases/latest")
  tag=${url##*/}
fi
version=${tag#v}
case "$version" in
  ''|*[!0-9A-Za-z.-]*) echo 'Invalid DUBBO_VERSION' >&2; exit 1 ;;
esac
base="$releases/download/v$version"
name="dubbo-platform-$version-linux-$arch-linux-$arch"
[ ! -e "$name" ] || { echo "Move the existing $name aside first." >&2; exit 1; }
tmp=$(mktemp -d .dubbo-download.XXXXXXXX)
trap 'rm -rf "$tmp"' EXIT
(
  cd "$tmp"
  curl -fsSL --retry 3 -o checksums.sha512 "$base/checksums.sha512"
  curl -fsSL --retry 3 -o "$name.tar.gz" "$base/$name.tar.gz"
  awk -v file="$name.tar.gz" '$2==file {print $1 "  " file}' checksums.sha512 > selected.sha512
  test -s selected.sha512
  if command -v sha512sum >/dev/null; then
    sha512sum -c selected.sha512
  else
    shasum -a 512 -c selected.sha512
  fi
  tar -xzf "$name.tar.gz"
  test -x "$name/dubbo-admin"
)
mv "$tmp/$name" .
echo "Run ./$name/dubbo-admin version to check the CLI."

