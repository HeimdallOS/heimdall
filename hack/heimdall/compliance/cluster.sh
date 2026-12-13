#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Boots a QEMU cluster from a published HeimdallOS installer image, or
# destroys it. The cluster is sized to the runner: three control planes and
# two workers when the runner has the CPUs and memory for them, otherwise one
# control plane and two workers.
#
# The installer image is copied into a plain HTTP registry on the runner, so
# the nodes pull it without credentials even while the packages on ghcr.io
# are private. The installer of a BIOS build carries only a UKI, so the
# kernel and initramfs to boot come from the imager image of the same version.
#
# Usage:
#   hack/heimdall/compliance/cluster.sh create
#   hack/heimdall/compliance/cluster.sh destroy
#
# Settings, from the environment:
#   INSTALLER_IMAGE  image to test, for example ghcr.io/heimdallos/installer:v1.15.0-dev.8
#   IMAGER_IMAGE     imager of the same version; derived from INSTALLER_IMAGE by default
#   TALOSCTL         talosctl binary to drive the cluster with
#   CNI_BUNDLE       directory with talosctl-cni-bundle-<arch>.tar.gz
#   STATE_DIR        where the talosconfig, kubeconfig and cluster.json go
#   LOG_DIR          where destroy writes the cluster logs

set -euo pipefail

CLUSTER_NAME="compliance"
# A separate network and registry port from the release and e2e-qemu
# workflows, so a cluster left by one of them does not get in the way.
CLUSTER_CIDR="172.20.3.0/24"
BRIDGE_ADDRESS="172.20.3.1"
FIRST_NODE="172.20.3.2"
REGISTRY_CONTAINER="heimdall-compliance-registry"
REGISTRY_PORT="5006"

: "${TALOSCTL:?TALOSCTL must point to a talosctl binary}"
: "${STATE_DIR:?STATE_DIR must name a directory for the cluster state}"

# The QEMU provisioner needs root. sudo drops the environment, so HOME and
# PATH are passed explicitly.
as_root() {
  sudo env HOME=/root PATH="${PATH}" "$@"
}

size_cluster() {
  local cpus memory_mb
  cpus="$(nproc)"
  memory_mb="$(awk '/^MemAvailable:/ { print int($2 / 1024) }' /proc/meminfo)"

  # Three control planes with 2 CPUs and 3 GiB each and two workers with
  # 6 CPUs and 7 GiB each need 18 CPUs and 23 GiB, plus 4 GiB for the runner.
  if (( cpus >= 20 && memory_mb >= 27648 )); then
    CONTROLPLANES=3 CONTROLPLANE_CPUS=2 CONTROLPLANE_MEMORY=3072 WORKERS=2 WORKER_CPUS=6 WORKER_MEMORY=7168
  else
    CONTROLPLANES=1 CONTROLPLANE_CPUS=2 CONTROLPLANE_MEMORY=3072 WORKERS=2 WORKER_CPUS=4 WORKER_MEMORY=6144
  fi

  echo "runner has ${cpus} CPUs and ${memory_mb} MiB available:" \
    "${CONTROLPLANES} control planes and ${WORKERS} workers" >&2
}

prepare_images() {
  local tag="${INSTALLER_IMAGE##*:}" extract="${STATE_DIR}/boot"
  local imager="${IMAGER_IMAGE:-${INSTALLER_IMAGE/\/installer:/\/imager:}}"

  docker rm -f "${REGISTRY_CONTAINER}" >/dev/null 2>&1 || true
  docker run -d --name "${REGISTRY_CONTAINER}" -p "0.0.0.0:${REGISTRY_PORT}:5000" registry:2 >/dev/null

  crane copy --insecure "${INSTALLER_IMAGE}" "127.0.0.1:${REGISTRY_PORT}/heimdallos/installer:${tag}"
  CLUSTER_INSTALLER="${BRIDGE_ADDRESS}:${REGISTRY_PORT}/heimdallos/installer:${tag}"

  mkdir -p "${extract}"
  crane export --platform linux/amd64 "${imager}" - \
    | tar -xf - -C "${extract}" usr/install/amd64/vmlinuz usr/install/amd64/initramfs.xz
  VMLINUZ="${extract}/usr/install/amd64/vmlinuz"
  INITRAMFS="${extract}/usr/install/amd64/initramfs.xz"

  cat > "${STATE_DIR}/registry-mirror.yaml" <<PATCH
machine:
  registries:
    mirrors:
      ${BRIDGE_ADDRESS}:${REGISTRY_PORT}:
        endpoints:
          - http://${BRIDGE_ADDRESS}:${REGISTRY_PORT}
PATCH
}

create() {
  : "${INSTALLER_IMAGE:?INSTALLER_IMAGE must name the installer image to test}"
  : "${CNI_BUNDLE:?CNI_BUNDLE must name the directory with the talosctl CNI bundle}"

  mkdir -p "${STATE_DIR}"
  size_cluster
  # Sparse VM disks avoid reserving 60--100 GiB on an 80 GiB runner.
  # Still require room for the guest filesystems and extracted boot images.
  local available_kb
  available_kb="$(df -Pk "${STATE_DIR}" | awk 'END {print $4}')"
  if (( available_kb < 25 * 1024 * 1024 )); then
    echo "compliance: fewer than 25 GiB free before boot; free runner disk space before retrying" >&2
    return 1
  fi
  prepare_images

  # A cluster left by an interrupted run holds the network and the disks.
  as_root "${TALOSCTL}" cluster destroy --provisioner qemu --name "${CLUSTER_NAME}" >/dev/null 2>&1 || true

  # SeaBIOS instead of OVMF: on our runners, which are VMs with nested KVM,
  # OVMF stops before printing anything in about half of the boots.
  as_root "${TALOSCTL}" cluster create \
    --provisioner qemu \
    --name "${CLUSTER_NAME}" \
    --talosconfig "${STATE_DIR}/talosconfig" \
    --controlplanes "${CONTROLPLANES}" \
    --workers "${WORKERS}" \
    --cpus "${CONTROLPLANE_CPUS}" \
    --cpus-workers "${WORKER_CPUS}" \
    --memory "${CONTROLPLANE_MEMORY}" \
    --memory-workers "${WORKER_MEMORY}" \
    --disk 20480 \
    --disk-preallocate=false \
    --mtu 1430 \
    --cidr "${CLUSTER_CIDR}" \
    --with-uefi=false \
    --with-init-node=false \
    --install-image "${CLUSTER_INSTALLER}" \
    --vmlinuz-path "${VMLINUZ}" \
    --initrd-path "${INITRAMFS}" \
    --cni-bundle-url "${CNI_BUNDLE}/talosctl-cni-bundle-\${ARCH}.tar.gz" \
    --config-patch "@${STATE_DIR}/registry-mirror.yaml" \
    --wait-timeout 40m

  as_root chown "$(id -u):$(id -g)" "${STATE_DIR}/talosconfig"
  "${TALOSCTL}" --talosconfig "${STATE_DIR}/talosconfig" config node "${FIRST_NODE}"
  "${TALOSCTL}" --talosconfig "${STATE_DIR}/talosconfig" kubeconfig --force "${STATE_DIR}/kubeconfig"

  cat > "${STATE_DIR}/cluster.json" <<JSON
{"controlplanes": ${CONTROLPLANES}, "workers": ${WORKERS}, "installer": "${INSTALLER_IMAGE}"}
JSON
}

destroy() {
  local log_dir="${LOG_DIR:-${STATE_DIR}}"
  mkdir -p "${log_dir}"

  as_root "${TALOSCTL}" cluster destroy \
    --provisioner qemu \
    --name "${CLUSTER_NAME}" \
    --save-cluster-logs-archive-path "${log_dir}/cluster-logs.tar.gz" \
    --save-support-archive-path "${log_dir}/support.zip" || true
  as_root chown -R "$(id -u):$(id -g)" "${log_dir}" || true
  docker rm -f "${REGISTRY_CONTAINER}" >/dev/null 2>&1 || true
}

case "${1:-}" in
  create) create ;;
  destroy) destroy ;;
  *)
    echo "usage: $0 create|destroy" >&2
    exit 2
    ;;
esac
