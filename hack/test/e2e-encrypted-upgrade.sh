#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Upgrades a node with encrypted STATE and EPHEMERAL volumes from the stable
# release to the version that was built, and rolls it back. cryptsetup of each
# version has to open the volumes the other one wrote. The test is
# upgradeStableToCurrentEncryptedRollback in internal/integration/provision.
#
# The node boots the stable release from its kernel and initramfs, so run
# `make release-artifacts` for that release first. The installer to upgrade to
# comes from IMAGE_REGISTRY, a plain HTTP registry on the cluster bridge.
#
# Run it through `make e2e-encrypted-upgrade` after the build, as root (the
# QEMU provisioner needs it); hack/heimdall/e2e-qemu.sh does that.

set -euo pipefail

: "${TAG:?TAG must name the version that was built}"
: "${IMAGE_REGISTRY:?IMAGE_REGISTRY must name the registry the node pulls the installer from}"
: "${INTEGRATION_TEST:?INTEGRATION_TEST must be the path of the provision test binary}"
: "${TALOSCTL:?TALOSCTL must be the path of talosctl}"
: "${ARTIFACTS:?ARTIFACTS must be the build output directory}"

SUITE="provision.UpgradeSuite.enc-rb-${TAG}-TR1"

# go test passes when -test.run matches nothing, so make sure the suite ran.
log="$(mktemp)"
trap 'rm -f "${log}"' EXIT

"${INTEGRATION_TEST}" -test.v -test.timeout 60m \
  -test.run "TestIntegration/${SUITE//./\\.}" \
  -talos.talosctlpath "${TALOSCTL}" \
  -talos.provision.cidr 172.20.1.0/24 \
  -talos.provision.mtu 1400 \
  -talos.provision.cni-bundle-url "${ARTIFACTS}/talosctl-cni-bundle-\${ARCH}.tar.gz" \
  -talos.provision.target-installer-registry "${IMAGE_REGISTRY}" \
  -talos.provision.registry-mirror "${IMAGE_REGISTRY}=http://${IMAGE_REGISTRY}" \
  2>&1 | tee "${log}"

grep -q -- "--- PASS: TestIntegration/${SUITE}/TestRolling" "${log}" || {
  echo "e2e-encrypted-upgrade: ${SUITE} did not run" >&2
  exit 1
}

# The test only sees whether the volumes open. A program that crashes on the
# node, such as lvm, shows up in the console log.
if tar -xzOf "/tmp/logs-enc-rb-${TAG}.tar.gz" | grep -a "segfault at"; then
  echo "e2e-encrypted-upgrade: a program crashed on the node" >&2
  exit 1
fi
