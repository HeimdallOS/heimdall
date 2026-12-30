#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Writes the HeimdallOS changes of a release as a series of patch files, with a
# README that explains how to apply them to a Talos checkout. The series starts
# from the Talos release tag in hack/heimdall/upstream/base.json once it is
# merged, otherwise from the fork point; applied in order to that commit, the
# patches produce a tree identical to the release.
#
# Usage: hack/heimdall/export-patches.sh <version> <output-directory>

set -euo pipefail

FORK_POINT="${FORK_POINT:-60990b12d8c5914b9ae0cdfd45632d81d3342342}"

VERSION="${1:?usage: $0 <version> <output-directory>}"
OUTPUT="${2:?usage: $0 <version> <output-directory>}"
DIR="${OUTPUT}/heimdall-patches-${VERSION}"

mkdir -p "${DIR}"

# Once the series is merged onto a Talos release tag, the patches start from
# that tag: the first one is the merge, holding every HeimdallOS change up to
# it, and the next ones are the changes made after it.
UPSTREAM_COMMIT="$(sed -nE 's/^  "commit": "([0-9a-f]{40})",$/\1/p' hack/heimdall/upstream/base.json)"
UPSTREAM_TAG="$(sed -nE 's/^  "tag": "([^"]+)",$/\1/p' hack/heimdall/upstream/base.json)"
BASE="${FORK_POINT}"
BASE_NAME="commit ${FORK_POINT}"
FIRST_PARENT_BASE="${FORK_POINT}"
merge=""
if [[ -n "${UPSTREAM_COMMIT}" ]] && git merge-base --is-ancestor "${UPSTREAM_COMMIT}" "${VERSION}"; then
  # The first commit on the main line that contains the tag: the merge of the
  # pull request that brought the tag in.
  for commit in $(git rev-list --first-parent --reverse "${FORK_POINT}..${VERSION}"); do
    if git merge-base --is-ancestor "${UPSTREAM_COMMIT}" "${commit}"; then
      merge="${commit}"
      break
    fi
  done
  if [[ -n "${merge}" ]]; then
    BASE="${UPSTREAM_COMMIT}"
    BASE_NAME="${UPSTREAM_TAG} (commit ${UPSTREAM_COMMIT})"
    FIRST_PARENT_BASE="${merge}"
  fi
fi

n=0
if [[ -n "${merge}" ]]; then
  n=1
  {
    echo "Subject: HeimdallOS changes merged onto Talos Linux ${UPSTREAM_TAG}"
    echo "Commit: ${merge}"
    echo
    git diff --binary "${UPSTREAM_COMMIT}" "${merge}"
  } > "${DIR}/0001-HeimdallOS-changes-merged-onto-Talos-${UPSTREAM_TAG//[^A-Za-z0-9]/-}.patch"
fi
for commit in $(git rev-list --first-parent --reverse "${FIRST_PARENT_BASE}..${VERSION}"); do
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

if [[ "${n}" -eq 1 ]]; then counted="This patch turns"; else counted="These ${n} patches turn"; fi

cat > "${DIR}/README.md" <<README
# HeimdallOS ${VERSION} as a patch series

${counted} Talos Linux at ${BASE_NAME}
into HeimdallOS ${VERSION}. Applied in order, the patches produce a tree identical to
the ${VERSION} tag.

    git clone https://github.com/siderolabs/talos && cd talos
    git checkout ${BASE}
    for p in /path/to/heimdall-patches-${VERSION}/*.patch; do git apply --binary --index "\$p"; done

Each file starts with the subject of the change and the HeimdallOS commit it
was taken from. To carry only some of the changes, for example the fixes,
apply the files you need with \`git apply --3way\`.
README

# Check the claim in the README before publishing it.
check="$(mktemp -d)"
git worktree add --quiet --detach "${check}" "${BASE}"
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
