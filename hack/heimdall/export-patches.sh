#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Writes the HeimdallOS changes between the Talos fork point and a release as
# a series of patch files, one for every first-parent commit, with a README
# that explains how to apply them to a Talos checkout. Applied in order to the
# fork point, the patches produce a tree identical to the release.
#
# Usage: hack/heimdall/export-patches.sh <version> <output-directory>

set -euo pipefail

FORK_POINT="${FORK_POINT:-60990b12d8c5914b9ae0cdfd45632d81d3342342}"

VERSION="${1:?usage: $0 <version> <output-directory>}"
OUTPUT="${2:?usage: $0 <version> <output-directory>}"
DIR="${OUTPUT}/heimdall-patches-${VERSION}"

mkdir -p "${DIR}"

n=0
for commit in $(git rev-list --first-parent --reverse "${FORK_POINT}..${VERSION}"); do
  n=$((n + 1))
  subject="$(git log -1 --format=%s "${commit}")"
  # A merge commit names the pull request; its first body line is the title.
  if [[ "$(git rev-list --parents -n 1 "${commit}" | wc -w)" -gt 2 ]]; then
    title="$(git log -1 --format=%b "${commit}" | head -n 1)"
    [[ -n "${title}" ]] && subject="${title} (${subject})"
  fi
  name="$(printf '%s' "${subject%% (Merge pull request*}" | tr -c 'A-Za-z0-9' '-' | sed -E 's/-+/-/g; s/^-|-$//g' | cut -c1-70)"
  {
    echo "Subject: ${subject}"
    echo "Commit: ${commit}"
    echo
    git diff --binary "${commit}^1" "${commit}"
  } > "${DIR}/$(printf '%04d' "${n}")-${name}.patch"
done

cat > "${DIR}/README.md" <<README
# HeimdallOS ${VERSION} as a patch series

These ${n} patches turn Talos Linux at commit ${FORK_POINT}
into HeimdallOS ${VERSION}. Applied in order, they produce a tree identical to
the ${VERSION} tag.

    git clone https://github.com/siderolabs/talos && cd talos
    git checkout ${FORK_POINT}
    for p in /path/to/heimdall-patches-${VERSION}/*.patch; do git apply --binary --index "\$p"; done

Each file starts with the subject of the change and the HeimdallOS commit it
was taken from. To carry only some of the changes, for example the fixes,
apply the files you need with \`git apply --3way\`.
README

# Check the claim in the README before publishing it.
check="$(mktemp -d)"
git worktree add --quiet --detach "${check}" "${FORK_POINT}"
(
  cd "${check}"
  for patch in "${DIR}"/*.patch; do
    git apply --binary --index --whitespace=nowarn "${patch}"
  done
  git diff --cached --quiet "${VERSION}"
)
git worktree remove --force "${check}"

tar -C "${OUTPUT}" -czf "${OUTPUT}/heimdall-patches-${VERSION}.tar.gz" "heimdall-patches-${VERSION}"
echo "${n} patches in ${OUTPUT}/heimdall-patches-${VERSION}.tar.gz"
