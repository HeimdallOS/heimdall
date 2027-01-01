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
# end-to-end test of the in-cluster discovery service. full is qemu with three control plane
# nodes and with the tests that reboot, reset and reconfigure nodes.

set -euo pipefail

SUITE="${1:-qemu}"

: "${TAG:?TAG must name the version that was built}"
: "${IMAGE_REGISTRY:?IMAGE_REGISTRY must name the registry the cluster pulls the installer from}"

# The cluster has the name of the make target that boots it.
case "${SUITE}" in
  qemu)
    CLUSTER_NAME=e2e-qemu
    ;;
  full)
    CLUSTER_NAME=e2e-qemu
    # Four nodes have to fit into the memory of the runner. The storage tests need up to four
    # empty disks and skip themselves when a node has fewer. An earlier test leaves one in use.
    export SHORT_INTEGRATION_TEST=no
    export QEMU_CONTROLPLANES=3 QEMU_CPUS=2 QEMU_MEMORY_CONTROLPLANES=4096
    export QEMU_EXTRA_DISKS=5 QEMU_EXTRA_DISKS_DRIVERS=ide,nvme QEMU_EXTRA_DISKS_SIZE=10240
    # k8s.TinkSuite runs the system in a pod. hack/test/e2e.sh names an image that we do not build,
    # and the last flag wins.
    export EXTRA_TEST_ARGS="${EXTRA_TEST_ARGS:-} -talos.image=${IMAGE_REGISTRY}/${USERNAME:?USERNAME must name the owner of the images}/talos"
    # These tests need the images and the small cluster of the qemu suite, which runs them.
    unset WITH_TEST
    ;;
  discovery)
    CLUSTER_NAME=e2e-discovery
    ;;
  *)
    echo "e2e-qemu: unknown suite ${SUITE}; use qemu, full or discovery" >&2
    exit 1
    ;;
esac

TALOSCTL="_out/talosctl-linux-amd64"

if [[ ! -x "${TALOSCTL}" ]]; then
  echo "e2e-qemu: ${TALOSCTL} is missing; build it with make talosctl-linux-amd64 first" >&2
  exit 1
fi

settings=("PATH=${PATH}" "HOME=/root" "PWD=${PWD}")

while IFS= read -r setting; do
  settings+=("${setting}")
done < <(env | grep -E '^(TAG|ABBREV_TAG|SHA|USERNAME|IMAGE_REGISTRY|SHORT_INTEGRATION_TEST|REGISTRY_MIRROR_FLAGS|EXTRA_TEST_ARGS|INTEGRATION_TEST_RUN|CI|GITHUB_STEP_NAME|WITH_[A-Z0-9_]+|QEMU_[A-Z0-9_]+|NODEAPI_[A-Z0-9_]+)=' || true)

# A cluster left by an interrupted run holds the network and the disks.
sudo env "${settings[@]}" "${TALOSCTL}" cluster destroy --provisioner qemu --name "${CLUSTER_NAME}" >/dev/null 2>&1 || true

# talosctl writes to the first talosconfig that exists: $TALOSCONFIG, then
# ~/.talos/config. hack/test/e2e.sh points TALOSCONFIG at a file it has not
# created yet, so a /root/.talos/config left by an earlier job takes the new
# cluster's context, while the integration tests read $TALOSCONFIG, find no
# endpoints and fail with "failed to determine endpoints". On a CI runner,
# root's own talosconfig and kubeconfig can only be such leftovers.
if [[ "${CI:-false}" == "true" ]]; then
  sudo rm -f /root/.talos/config /root/.kube/config
fi

exec sudo env "${settings[@]}" make "${CLUSTER_NAME}"
