#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Makes the tree that is published and tested: a copy of the repository whose
# application has the file images.yaml with the images that belong to it.
#
#   stage.sh <directory>
#
# NODE_IMAGE, PROVISIONER_IMAGE and INSTALLER_IMAGE are those images, with their
# digests. UNPINNED=yes accepts the first two without one, for a test whose
# images are in no registry.
set -euo pipefail

out="${1:?say where the copy goes}"
tools="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
app="packages/apps/heimdallos"
digest='@sha256:[0-9a-f]{64}$'
name='^[a-z0-9.:/_-]+'

pinned() { # what, image
  [[ "$2" =~ ${name}${digest} ]] || { echo "the $1 image has no digest: $2" >&2; exit 1; }
}

: "${NODE_IMAGE:?}" "${PROVISIONER_IMAGE:?}" "${INSTALLER_IMAGE:?}"
if [ "${UNPINNED:-no}" != yes ]; then
  pinned node "${NODE_IMAGE}"
  pinned provisioner "${PROVISIONER_IMAGE}"
fi
pinned installer "${INSTALLER_IMAGE}"
release="$(sed -n 's/^appVersion: *//p' "${tools}/../repos/heimdallos/${app}/Chart.yaml")"
[[ "${INSTALLER_IMAGE}" == "ghcr.io/heimdallos/installer:v${release}@"* ]] ||
  { echo "the installer is not that of v${release}: ${INSTALLER_IMAGE}" >&2; exit 1; }

[ ! -e "${out}/heimdallos" ] || { echo "${out}/heimdallos exists already" >&2; exit 1; }
mkdir -p "${out}"
cp -RL "${tools}/../repos/heimdallos" "${out}/heimdallos"
printf '%s: "%s"\n' node "${NODE_IMAGE}" provisioner "${PROVISIONER_IMAGE}" installer "${INSTALLER_IMAGE}" \
  >"${out}/heimdallos/${app}/images.yaml"
echo "${out}/heimdallos"
