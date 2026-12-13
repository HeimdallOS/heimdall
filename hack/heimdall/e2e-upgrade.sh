#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Checks that an upgrade to the build under test keeps what existing clusters
# depend on, and that a new install gets the HeimdallOS defaults.
#
#   hack/heimdall/e2e-upgrade.sh talos      boots a cluster on Talos v1.14.8, created by
#                                           the Talos talosctl, and upgrades it
#   hack/heimdall/e2e-upgrade.sh previous   boots a cluster on the previous HeimdallOS
#                                           build and upgrades it
#   hack/heimdall/e2e-upgrade.sh fresh      installs the build under test
#
# The source clusters run with automatic hostnames (the DHCP server does not
# hand out names) and with the kubelet image that their configuration names,
# ghcr.io/siderolabs/kubelet. After the upgrade every node must keep its
# hostname, its Kubernetes node name and its kubelet image. A fresh node must
# get a heimdall- hostname and the ghcr.io/heimdallos/kubelet image.
#
# The talos mode then runs `talosctl upgrade-k8s`, which moves the kubelet to
# ghcr.io/heimdallos/kubelet, and checks that the cluster stays healthy.
#
# Run as root from the repository root after the build, with TAG naming the
# build and IMAGE_REGISTRY the registry the nodes pull its installer from.
# With RECORD_DIR set, the commands that show the result are also recorded
# with asciinema into that directory, for the documentation.

set -euo pipefail

MODE="${1:?usage: $0 talos|previous|fresh}"

: "${TAG:?TAG must name the version that was built}"
: "${IMAGE_REGISTRY:?IMAGE_REGISTRY must name the registry the cluster pulls the installer from}"

TALOS_SOURCE_VERSION="${TALOS_SOURCE_VERSION:-v1.14.8}"
# Sidero publishes no ghcr.io/siderolabs/installer image for Talos v1.14 and
# later: the installer comes from the Image Factory. This is its schematic
# without extensions.
TALOS_SOURCE_INSTALLER="${TALOS_SOURCE_INSTALLER:-factory.talos.dev/metal-installer/376567988ad370138ad8b2698212367b8edcb69b5fd68c80be1f2ec7d603b4ba:${TALOS_SOURCE_VERSION}}"
PREVIOUS_SOURCE_VERSION="${PREVIOUS_SOURCE_VERSION:-v1.15.0-heimdall.1}"

TALOSCTL="${PWD}/_out/talosctl-linux-amd64"
TARGET_INSTALLER="${IMAGE_REGISTRY}/heimdallos/installer:${TAG}"
CLUSTER="upgrade-${MODE}"
WORK="$(mktemp -d "/tmp/e2e-upgrade-${MODE}.XXXXXX")"
REGISTRY_PATCH="${PWD}/hack/heimdall/e2e-local-registry.yaml"
CONTROLPLANE=172.20.1.2
WORKER=172.20.1.3
NODES=("${CONTROLPLANE}" "${WORKER}")

export TALOSCONFIG="${WORK}/talosconfig"

log() {
  echo "e2e-upgrade ${MODE}: $*" >&2
}

fail() {
  log "FAIL: $*"
  exit 1
}

# source_talosctl is the talosctl that creates and destroys the source cluster.
source_talosctl="${TALOSCTL}"

cleanup() {
  "${source_talosctl}" cluster destroy --provisioner qemu --name "${CLUSTER}" \
    --save-cluster-logs-archive-path="/tmp/logs-${CLUSTER}.tar.gz" >/dev/null 2>&1 || true
  rm -rf "${WORK}"
}

trap cleanup EXIT

# download_talos_release_file fetches a release file of siderolabs/talos and checks it against the release checksums.
download_talos_release_file() {
  local name="$1"

  curl -fsSL --retry 5 -o "${WORK}/${name}" \
    "https://github.com/siderolabs/talos/releases/download/${TALOS_SOURCE_VERSION}/${name}"
  (cd "${WORK}" && grep " ${name}\$" sha256sum.txt | sha256sum -c -)
}

prepare_talos_source() {
  curl -fsSL --retry 5 -o "${WORK}/sha256sum.txt" \
    "https://github.com/siderolabs/talos/releases/download/${TALOS_SOURCE_VERSION}/sha256sum.txt"

  for name in talosctl-linux-amd64 vmlinuz-amd64 initramfs-amd64.xz; do
    download_talos_release_file "${name}"
  done

  chmod +x "${WORK}/talosctl-linux-amd64"
  source_talosctl="${WORK}/talosctl-linux-amd64"
}

# prepare_previous_source takes the kernel and initramfs out of the installer
# of the previous build. That installer ships them only inside the unified
# kernel image, so objcopy extracts its .linux and .initrd sections.
prepare_previous_source() {
  local image="ghcr.io/heimdallos/installer:${PREVIOUS_SOURCE_VERSION}"
  local uki="${WORK}/usr/install/amd64/vmlinuz.efi"

  command -v objcopy >/dev/null || fail "objcopy is required; install binutils"

  crane export --platform linux/amd64 "${image}" - |
    tar -x -C "${WORK}" usr/install/amd64/vmlinuz.efi

  objcopy -O binary --only-section=.linux "${uki}" "${WORK}/vmlinuz-amd64"
  objcopy -O binary --only-section=.initrd "${uki}" "${WORK}/initramfs-amd64.xz"
  [[ -s "${WORK}/vmlinuz-amd64" && -s "${WORK}/initramfs-amd64.xz" ]] ||
    fail "${image} holds no kernel or initramfs in its unified kernel image"
}

# The configurations of existing clusters name Sidero's kubelet image; the
# previous build generated the same. The Talos talosctl writes it on its own.
write_legacy_kubelet_patch() {
  cat > "${WORK}/legacy-kubelet.yaml" <<EOF
apiVersion: v1alpha1
kind: KubeletConfig
image: ghcr.io/siderolabs/kubelet:v$1
EOF
}

create_cluster() {
  local -a extra=("$@")

  "${source_talosctl}" cluster create dev \
    --name "${CLUSTER}" \
    --controlplanes 1 \
    --workers 1 \
    --cpus 2 \
    --memory 4096 \
    --memory-workers 3072 \
    --disk 10240 \
    --cidr 172.20.1.0/24 \
    --mtu 1430 \
    --with-uefi=false \
    --disable-dhcp-hostname \
    --config-patch "@${REGISTRY_PATCH}" \
    --vmlinuz-path "${WORK}/vmlinuz-amd64" \
    --initrd-path "${WORK}/initramfs-amd64.xz" \
    "${extra[@]}"

  "${TALOSCTL}" config node "${CONTROLPLANE}"
}

# show prints a command and runs it, recording both when RECORD_DIR is set.
show() {
  local name="$1"
  shift

  local cmd="$*"

  if [[ -n "${RECORD_DIR:-}" ]] && command -v asciinema >/dev/null; then
    mkdir -p "${RECORD_DIR}"
    # The recording is for the documentation only: if asciinema cannot run
    # here, the check still runs the command (a second run of upgrade-k8s
    # finds nothing to change).
    asciinema rec --quiet --overwrite --cols 120 --rows 30 \
      --command "echo '\$ ${cmd//${TALOSCTL}/talosctl}'; ${cmd}" "${RECORD_DIR}/${MODE}-${name}.cast" ||
      { log "recording ${name} failed, running the command without it"; eval "${cmd}"; }
  else
    echo "\$ ${cmd//${TALOSCTL}/talosctl}"
    eval "${cmd}"
  fi
}

node_value() {
  local node="$1" resource="$2" path="$3"

  "${TALOSCTL}" -n "${node}" get "${resource}" -o jsonpath="${path}"
}

# snapshot prints, for every node, what an upgrade must not change.
snapshot() {
  for node in "${NODES[@]}"; do
    printf '%s hostname=%s nodename=%s kubelet=%s\n' "${node}" \
      "$(node_value "${node}" hostnamestatus '{.spec.hostname}')" \
      "$(node_value "${node}" nodename '{.spec.nodename}')" \
      "$(node_value "${node}" kubeletspec '{.spec.image}')"
  done
}

wait_healthy() {
  "${TALOSCTL}" health --control-plane-nodes "${CONTROLPLANE}" --worker-nodes "${WORKER}" --wait-timeout 20m
}

check_legacy_names() {
  local before="$1"

  while read -r node hostname _ kubelet; do
    [[ "${hostname}" == hostname=talos-* ]] || fail "${node}: expected a generated talos- hostname before the upgrade, got ${hostname#hostname=}"
    [[ "${kubelet}" == kubelet=ghcr.io/siderolabs/kubelet:* ]] || fail "${node}: expected Sidero's kubelet image before the upgrade, got ${kubelet#kubelet=}"
  done < "${before}"
}

upgrade_and_compare() {
  snapshot > "${WORK}/before.txt"
  cat "${WORK}/before.txt" >&2
  check_legacy_names "${WORK}/before.txt"
  show before-hostname "${TALOSCTL} -n ${CONTROLPLANE},${WORKER} get hostnamestatus"
  show before-kubelet "${TALOSCTL} -n ${CONTROLPLANE},${WORKER} get kubeletspec"

  for node in "${NODES[@]}"; do
    log "upgrading ${node} to ${TARGET_INSTALLER}"
    "${TALOSCTL}" -n "${node}" upgrade --image "${TARGET_INSTALLER}" --wait --timeout 20m
  done

  wait_healthy

  for node in "${NODES[@]}"; do
    tag="$("${TALOSCTL}" -n "${node}" version --short | awk '/^Server:/ {server=1} server && /Tag:/ {print $2; exit}')"
    [[ "${tag}" == "${TAG}" ]] || fail "${node} runs ${tag} after the upgrade, expected ${TAG}"
  done

  snapshot > "${WORK}/after.txt"
  cat "${WORK}/after.txt" >&2

  if ! diff -u "${WORK}/before.txt" "${WORK}/after.txt" >&2; then
    fail "the upgrade changed a hostname, a Kubernetes node name or a kubelet image"
  fi

  show after-hostname "${TALOSCTL} -n ${CONTROLPLANE},${WORKER} get hostnamestatus"
  show after-kubelet "${TALOSCTL} -n ${CONTROLPLANE},${WORKER} get kubeletspec"
  log "PASS: hostnames, node names and kubelet images are the same after the upgrade"
}

# upgrade_kubernetes runs upgrade-k8s on the upgraded cluster: it moves the
# kubelet from Sidero's image to ghcr.io/heimdallos/kubelet.
upgrade_kubernetes() {
  local version
  version="$(grep -oP 'DefaultKubernetesVersion = "\K[^"]+' pkg/machinery/constants/constants.go)"

  show upgrade-k8s "${TALOSCTL} -n ${CONTROLPLANE} upgrade-k8s --to ${version}"

  wait_healthy

  for node in "${NODES[@]}"; do
    image="$(node_value "${node}" kubeletspec '{.spec.image}')"
    [[ "${image}" == "ghcr.io/heimdallos/kubelet:v${version}" ]] || fail "${node} runs kubelet ${image} after upgrade-k8s, expected ghcr.io/heimdallos/kubelet:v${version}"
  done

  show after-k8s "${TALOSCTL} -n ${CONTROLPLANE},${WORKER} get kubeletspec"
  log "PASS: upgrade-k8s moved the kubelet to ghcr.io/heimdallos/kubelet and the cluster is healthy"
}

check_fresh_install() {
  wait_healthy

  snapshot > "${WORK}/fresh.txt"
  cat "${WORK}/fresh.txt" >&2

  while read -r node hostname _ kubelet; do
    [[ "${hostname}" =~ ^hostname=heimdall-[a-z0-9]{3}-[a-z0-9]{3}$ ]] || fail "${node}: expected a generated heimdall- hostname, got ${hostname#hostname=}"
    [[ "${kubelet}" == kubelet=ghcr.io/heimdallos/kubelet:* ]] || fail "${node}: expected the ghcr.io/heimdallos/kubelet image, got ${kubelet#kubelet=}"
  done < "${WORK}/fresh.txt"

  show fresh-hostname "${TALOSCTL} -n ${CONTROLPLANE},${WORKER} get hostnamestatus"
  show fresh-kubelet "${TALOSCTL} -n ${CONTROLPLANE},${WORKER} get kubeletspec"
  log "PASS: a new install generates heimdall- hostnames and runs ghcr.io/heimdallos/kubelet"
}

case "${MODE}" in
  talos)
    prepare_talos_source
    create_cluster \
      --talos-version "${TALOS_SOURCE_VERSION}" \
      --install-image "${TALOS_SOURCE_INSTALLER}"
    upgrade_and_compare
    upgrade_kubernetes
    ;;
  previous)
    prepare_previous_source
    write_legacy_kubelet_patch "$(grep -oP 'DefaultKubernetesVersion = "\K[^"]+' pkg/machinery/constants/constants.go)"
    create_cluster \
      --talos-version "${PREVIOUS_SOURCE_VERSION}" \
      --install-image "ghcr.io/heimdallos/installer:${PREVIOUS_SOURCE_VERSION}" \
      --config-patch "@${WORK}/legacy-kubelet.yaml"
    upgrade_and_compare
    ;;
  fresh)
    cp _out/vmlinuz-amd64 _out/initramfs-amd64.xz "${WORK}/"
    create_cluster --install-image "${TARGET_INSTALLER}"
    check_fresh_install
    ;;
  *)
    fail "unknown mode; use talos, previous or fresh"
    ;;
esac
