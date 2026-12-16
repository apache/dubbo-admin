# Releasing Dubbo Admin

The [release workflow](../.github/workflows/release.yaml) builds the current
[platform](../docs/platform.md) on Linux amd64 and arm64. The CLI embeds the
Vue console. The controller, workload agent and Java xDS probe ship as separate images.

| Output | Distribution |
| --- | --- |
| `apache-dubbo-admin-<version>-src.zip` and signature | ASF Dubbo distribution, under `dubbo-admin/` |
| Two `dubbo-platform-*.tar.gz` bundles, `dubbo-admin-<version>.tgz` Helm chart and checksums | GitHub Releases in `apache/dubbo-admin` |
| `apache/dubbo-admin:<version>` | Admin service and console |
| `apache/dubbo-control-plane:<version>` | Kubernetes controller and injection webhook |
| `apache/dubbo-agent:<version>` | Workload sidecar |
| `apache/dubbo-demo:xds-probe-<version>` | Java verification and demo workloads |

The workflow archives exactly these four Docker Hub images for review. It does not push
Istio, Nacos, ZooKeeper or observability images. The standalone chart is
extracted from a reviewed bundle. Users can install the downloaded chart
directly with Helm. No separate chart repository is required.

## What happens on a tag push

Pushing a version tag such as `v0.8.0` to `apache/dubbo-admin` runs the
build, candidate assembly and draft upload in the same workflow. The draft
job checks the tag commit and the candidate manifest. It creates a draft
from the tagged `RELEASE_NOTES.md` or keeps the notes already on the draft.
It attaches the two Linux bundles, the standalone chart and
`checksums.sha512`. The source ZIP and image archives stay in the candidate
artifact. The upload uses the built-in GitHub token and requires no Docker
credentials or vote result.

If the upload is interrupted, rerun the **draft** job. It compares GitHub's
SHA-256 digests with the local files and uploads only missing assets.
It stops on a mismatch, a different target commit or a public release.
To check a downloaded candidate against its draft without uploading:

```sh
export MANIFEST_SHA512='<SHA-512 of SHA512SUMS from the candidate job>'
bash release/platform/github-assets.sh verify "$TAG" "$COMMIT" "$CANDIDATE_DIR"
```

## Prepare

1. Align `Release` in `pkg/installer/config.go` with `version` and `appVersion`
   in `charts/dubbo-admin/Chart.yaml`. Use a tag `v<version>` without
   `-dev` or `SNAPSHOT`.
2. The workflow defaults to the [Dubbo 3.3.8 source](https://github.com/apache/dubbo/commit/8307abdbdb970602acb420c1655ea7aace8bf00a).
   To override it, set the repository variable `DUBBO_SDK_COMMIT` to the full commit SHA
   of a compatible released `apache/dubbo` SDK. A manual candidate build
   can supply `sdk_commit` instead. Check that the SDK source and the image
   dependencies are eligible for redistribution. An SDK snapshot can be
   rehearsed on a branch.
3. Verify access to the four existing Docker Hub repositories and protect the GitHub environment
   `release` with reviewers and allowed release tags. Configure its secrets
   `DOCKERHUB_USERNAME` and `DOCKERHUB_TOKEN` for read and push access to
   those repositories. Enable the environment variable `RELEASE_ENABLED=true`.
   The publishing job uses the repository's built-in GitHub token with
   `contents: write`. It uses an existing Git tag and never replaces release assets.
4. Review the image IDs, SDK revision in each bundle's `VERSIONS`, dry runs
   and the standalone chart. For a local build, follow the platform build
   prerequisites and run from the Admin repository root with Docker support
   for the desired platforms. Move old `bin/release*` outputs aside first.

```sh
export DUBBO_SDK_DIR="$PWD/../dubbo"
TARGETARCH=amd64 bash release/platform/release.sh build
TARGETARCH=arm64 bash release/platform/release.sh build
SDK_COMMIT=$(git -C "$DUBBO_SDK_DIR" rev-parse HEAD) bash release/platform/release.sh assemble
(cd bin/release && shasum -a 512 -c SHA512SUMS)
```

Local rehearsals default to `dubbo-local/rehearsal`. Only the separate
`publish.sh` step pushes images. It creates the two architecture tags before
the version tag. If a push fails partway through, compare the existing tags
with the voted images before completing the missing uploads. The script stops
on existing final version tags. To fetch a released
bundle on Linux, run `DUBBO_VERSION=vX.Y.Z sh release/downloadDubboCandidate.sh`.

## Vote and promote

Only release candidates built from a reviewed tag in this repository can be
promoted. A branch run is a rehearsal. Follow the [Dubbo release
guide](https://dubbo.apache.org/en/contact/committer/release-guide/common/).
The release manager downloads the candidate artifact, verifies the hashes,
signs the source archive locally with a key listed in the Dubbo KEYS file,
and puts the signed source, its SHA-512 sidecar, the tag and the commit up
for the PMC vote. Retain the candidate run ID and the SHA-512 of
`SHA512SUMS` from the run summary in the vote record.

After approval, promote the signed source on ASF distribution. Run this
workflow manually **on the same tag** within the artifact retention period
(30 days or the repository limit). Enter the original `candidate_run`,
`manifest_sha512` and `vote_url` (the result thread on lists.apache.org).
The approver must read the result and match the tag, commit and digest.
The workflow checks the URL format and the candidate bytes. It cannot
determine the vote outcome. After approval, it verifies the draft against
the voted artifacts, pushes the four multi-platform images and publishes
the draft without rebuilding or re-uploading the bundles. If the artifact expires, prepare a new candidate
and repeat review. Never substitute a fresh build for voted artifacts.
