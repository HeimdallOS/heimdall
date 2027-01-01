#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Writes the release notes of a HeimdallOS release in Markdown to stdout.
#
# The change list covers the commits since the previous HeimdallOS release,
# or since the fork from Talos Linux for the first release, grouped by the
# Conventional Commit type of their subject.
#
# Usage: hack/heimdall/release-notes.sh <version> <commit> [images-file]
#
# images-file lists one published image reference with its digest per line;
# the workflow writes it after pushing the images.

set -euo pipefail

# The last commit taken from siderolabs/talos before the fork.
FORK_POINT="${FORK_POINT:-60990b12d8c5914b9ae0cdfd45632d81d3342342}"
REPOSITORY="${GITHUB_REPOSITORY:-HeimdallOS/heimdall}"

VERSION="${1:?usage: $0 <version> <commit> [images-file]}"
COMMIT="${2:?usage: $0 <version> <commit> [images-file]}"
IMAGES_FILE="${3:-}"

# Talos release tags are not reachable from our main branch, so the closest
# reachable v* tag, if any, is a previous HeimdallOS release.
PREVIOUS="$(git describe --tags --abbrev=0 --match 'v[0-9]*' "${COMMIT}^" 2>/dev/null || true)"

# The Talos release the patch series is merged onto. Its own commits are listed
# in the Talos release notes, so the change list leaves them out.
UPSTREAM_COMMIT="$(sed -nE 's/^  "commit": "([0-9a-f]{40})",$/\1/p' hack/heimdall/upstream/base.json)"
UPSTREAM_TAG="$(sed -nE 's/^  "tag": "([^"]+)",$/\1/p' hack/heimdall/upstream/base.json)"
EXCLUDE=()
BASED_ON=""
if [[ -n "${UPSTREAM_COMMIT}" ]] && git merge-base --is-ancestor "${UPSTREAM_COMMIT}" "${COMMIT}" 2>/dev/null; then
  EXCLUDE=("^${UPSTREAM_COMMIT}")
  BASED_ON=" It is built on Talos Linux ${UPSTREAM_TAG}, whose changes are described in the [Talos ${UPSTREAM_TAG} release notes](https://github.com/siderolabs/talos/releases/tag/${UPSTREAM_TAG}); the change list below covers only HeimdallOS changes."
fi

if [[ -n "${PREVIOUS}" ]]; then
  RANGE="${PREVIOUS}..${COMMIT}"
  SINCE="since ${PREVIOUS}"
else
  RANGE="${FORK_POINT}..${COMMIT}"
  SINCE="since the fork from Talos Linux"
fi

# Major and minor version of the Talos release this one is compatible with.
COMPAT="$(sed -E 's/^v([0-9]+)\.([0-9]+)\..*/\1.\2/' <<< "${VERSION}")"

INSTALLER="ghcr.io/heimdallos/installer:${VERSION}"

cat <<EOF
HeimdallOS ${VERSION} is built from commit \`${COMMIT:0:12}\`. HeimdallOS is a community fork of Talos Linux and keeps its API and machine configuration format, so this release works with configurations written for Talos ${COMPAT} and is managed with the same tools.${BASED_ON}

## Install and upgrade

Download \`talosctl\` for your system from the files of this release (\`talosctl-linux-amd64\`, \`talosctl-linux-arm64\`, \`talosctl-darwin-amd64\` or \`talosctl-darwin-arm64\`). It shows what \`reset\` and \`wipe\` will erase, asks you to confirm, and refuses a reset that would leave etcd without quorum. \`talosctl\` ${COMPAT} from the Talos Linux releases also works, because the API is the same.

\`talosctl-cni-bundle-amd64.tar.gz\` and \`talosctl-cni-bundle-arm64.tar.gz\` hold the CNI plugins that \`talosctl cluster create qemu\` downloads when it starts a local test cluster on a host that lacks them.

\`heimdall-patches-${VERSION}.tar.gz\` holds this release as a series of patches for Talos Linux, for those who build their own Talos with some or all HeimdallOS changes.

To install a new node, boot it from \`metal-amd64.iso\` or write \`metal-amd64.raw.zst\` to its disk, then apply a machine configuration that sets the installer image:

\`\`\`yaml
machine:
  install:
    image: ${INSTALLER}
\`\`\`

A node that runs Talos Linux or an earlier HeimdallOS release moves to this one with an ordinary upgrade, following the same rules for version steps as a Talos upgrade:

\`\`\`bash
talosctl upgrade --nodes <node> --image ${INSTALLER}
\`\`\`

A control plane node refuses to reboot, shut down, reset or roll back when etcd would lose its quorum. If you ask all three control plane nodes at once, one of them goes ahead and the other two return an error. Repeat the command for the next node when the first one is back. An upgrade of all three at once installs the new version everywhere, but only one node reboots into it.

These commands stop a node without this check:

- \`talosctl reboot --mode force\` does not stop the pods first.
- \`talosctl shutdown --force\` does not drain the node first.
- \`talosctl reset --force-quorum-loss\` needs the \`talosctl\` of this release.

The discovery service registry is off by default in HeimdallOS, so a new cluster does not send its member list to a hosted service. Set \`cluster.discovery.registries.service.endpoint\` or add a \`DiscoveryServiceConfig\` document to use a discovery service you run.

## Container images

EOF

if [[ -n "${IMAGES_FILE}" && -s "${IMAGES_FILE}" ]]; then
  echo '```text'
  cat "${IMAGES_FILE}"
  echo '```'
else
  echo "The images are published under \`ghcr.io/heimdallos\` with the tag \`${VERSION}\`."
fi

cat <<EOF

## Verify the release

Every image and every file of this release is signed with Sigstore keyless signing from the release workflow of \`${REPOSITORY}\`. The installer image also carries its SPDX software bill of materials as a signed attestation.

The release files include an SPDX, CycloneDX and Syft software bill of materials for every image and platform, the Trivy and Grype reports the release was checked with, and \`release.openvex.json\`, the OpenVEX document that lists the vulnerabilities the maintainers assessed as not affecting these exact image digests. The release was published only because neither scanner found a fixable high or critical vulnerability that this document does not cover. Every image carries the same document as a signed attestation of type \`https://openvex.dev/ns/v0.2.0\`. The commands below need cosign 3: cosign 2 does not read the attestation bundles that the release workflow writes.

\`\`\`bash
cosign verify ${INSTALLER} \\
  --certificate-identity-regexp '^https://github.com/${REPOSITORY}/\.github/workflows/heimdall-release\.yaml@' \\
  --certificate-oidc-issuer https://token.actions.githubusercontent.com

cosign verify-blob sha256sum.txt --bundle sha256sum.txt.bundle \\
  --certificate-identity-regexp '^https://github.com/${REPOSITORY}/\.github/workflows/heimdall-release\.yaml@' \\
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
sha256sum --check --ignore-missing sha256sum.txt

cosign verify-attestation ${INSTALLER} --type https://openvex.dev/ns/v0.2.0 \\
  --certificate-identity-regexp '^https://github.com/${REPOSITORY}/\.github/workflows/heimdall-release\.yaml@' \\
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \\
  | jq -r .payload | base64 -d | jq .predicate
\`\`\`

## Changes ${SINCE}

EOF

declare -A TITLES=(
  [feat]="New features"
  [fix]="Bug fixes"
  [perf]="Performance"
  [docs]="Documentation"
  [ci]="Build and release"
  [build]="Build and release"
  [other]="Other changes"
)

ORDER=(feat fix perf docs ci other)

declare -A SECTIONS=()

while IFS= read -r subject; do
  type="$(sed -nE 's/^([a-z]+)(\([^)]*\))?!?:.*/\1/p' <<< "${subject}")"

  case "${type}" in
    feat|fix|perf|docs|ci) ;;
    build) type=ci ;;
    *) type=other ;;
  esac

  SECTIONS[${type}]+="- ${subject}"$'\n'
done < <(git log --no-merges --format='%s' "${RANGE}" "${EXCLUDE[@]}")

for type in "${ORDER[@]}"; do
  if [[ -n "${SECTIONS[${type}]:-}" ]]; then
    printf '### %s\n\n%s\n' "${TITLES[${type}]}" "${SECTIONS[${type}]}"
  fi
done
