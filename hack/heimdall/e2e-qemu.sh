#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Boots a QEMU cluster from the images in _out and the registry on the runner
# and runs the integration tests, through `make e2e-qemu`.
#
# The QEMU provisioner needs root. sudo drops the caller's environment, so the
# test settings (TAG, IMAGE_REGISTRY, QEMU_*, WITH_* and the others below) are
# passed through explicitly; without them the cluster would use the defaults of
# hack/test/e2e-qemu.sh, which are sized for Sidero's CI.
#
# Usage: hack/heimdall/e2e-qemu.sh [suite], from the repository root, after the build.
# The suite names the script under hack/test: qemu (the default) runs e2e-qemu.sh, which
# boots a cluster and runs the integration tests; discovery runs e2e-discovery.sh, the
# end-to-end test of the in-cluster discovery service.

set -euo pipefail

SUITE="${1:-qemu}"

case "${SUITE}" in
  qemu)
    CLUSTER_NAME=e2e-qemu
    ;;
  discovery)
    CLUSTER_NAME=e2e-discovery
    ;;
  *)
    echo "e2e-qemu: unknown suite ${SUITE}; use qemu or discovery" >&2
    exit 1
    ;;
esac

: "${TAG:?TAG must name the version that was built}"
: "${IMAGE_REGISTRY:?IMAGE_REGISTRY must name the registry the cluster pulls the installer from}"

TALOSCTL="_out/talosctl-linux-amd64"

if [[ ! -x "${TALOSCTL}" ]]; then
  echo "e2e-qemu: ${TALOSCTL} is missing; build it with make talosctl-linux-amd64 first" >&2
  exit 1
fi

settings=("PATH=${PATH}" "HOME=/root" "PWD=${PWD}")

while IFS= read -r setting; do
  settings+=("${setting}")
done < <(env | grep -E '^(TAG|ABBREV_TAG|SHA|USERNAME|IMAGE_REGISTRY|SHORT_INTEGRATION_TEST|REGISTRY_MIRROR_FLAGS|EXTRA_TEST_ARGS|INTEGRATION_TEST_RUN|CI|GITHUB_STEP_NAME|WITH_[A-Z0-9_]+|QEMU_[A-Z0-9_]+)=' || true)

# A cluster left by an interrupted run holds the network and the disks.
sudo env "${settings[@]}" "${TALOSCTL}" cluster destroy --provisioner qemu --name "${CLUSTER_NAME}" >/dev/null 2>&1 || true

exec sudo env "${settings[@]}" make "e2e-${SUITE}"
