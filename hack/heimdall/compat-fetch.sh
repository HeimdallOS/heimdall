#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
set -euo pipefail

: "${COMPAT_RELEASE_DIR:?Set a private, disposable download directory}"
mkdir -p "${COMPAT_RELEASE_DIR}"
COMPAT_RELEASE_DIR="$(realpath "${COMPAT_RELEASE_DIR}")"
download() {
  curl -fsSL --retry 3 --connect-timeout 15 --max-time 300 "$1" -o "$2"
}
release_files() {
  local repository=$1 version=$2 directory=$3 manifest=$4
  shift 4
  mkdir -p "${directory}"
  local base="https://github.com/${repository}/releases/download/${version}"
  download "${base}/${manifest}" "${directory}/${manifest}"
  local file
  for file in "$@"; do
    download "${base}/${file}" "${directory}/${file}"
    awk -v file="${file}" '$2 == file || $2 == "*" file {print}' \
      "${directory}/${manifest}" > "${directory}/selected.sha256"
    test "$(wc -l < "${directory}/selected.sha256")" -eq 1
    (cd "${directory}" && sha256sum -c selected.sha256)
  done
}
release_files HeimdallOS/heimdall "${COMPAT_OS_VERSION:-v1.15.0-heimdall.1}" \
  "${COMPAT_RELEASE_DIR}/heimdall" sha256sum.txt vmlinuz-amd64 initramfs-amd64.xz
release_files siderolabs/talos v1.14.8 "${COMPAT_RELEASE_DIR}/v1.14.8" \
  sha256sum.txt talosctl-cni-bundle-amd64.tar.gz
cp "${COMPAT_RELEASE_DIR}/v1.14.8/talosctl-cni-bundle-amd64.tar.gz" "${COMPAT_RELEASE_DIR}/heimdall/"

[[ "${COMPAT_SUITE:-corpus}" == full ]] || exit 0
release_files siderolabs/talos v1.14.8 "${COMPAT_RELEASE_DIR}/v1.14.8" \
  sha256sum.txt talosctl-linux-amd64
release_files siderolabs/talos v1.15.0-rc.0 "${COMPAT_RELEASE_DIR}/v1.15.0-rc.0" \
  sha256sum.txt talosctl-linux-amd64 vmlinuz-amd64 initramfs-amd64.xz
cp "${COMPAT_RELEASE_DIR}/v1.14.8/talosctl-cni-bundle-amd64.tar.gz" "${COMPAT_RELEASE_DIR}/v1.15.0-rc.0/"
chmod +x "${COMPAT_RELEASE_DIR}"/v*/talosctl-linux-amd64

release_files budimanjojo/talhelper v3.1.17 "${COMPAT_RELEASE_DIR}/talhelper" \
  checksums.txt talhelper_linux_amd64.tar.gz
tar -xzf "${COMPAT_RELEASE_DIR}/talhelper/talhelper_linux_amd64.tar.gz" \
  -C "${COMPAT_RELEASE_DIR}/talhelper" talhelper
release_files cozystack/talm v0.36.0 "${COMPAT_RELEASE_DIR}/talm" \
  talm-checksums.txt talm-linux-amd64.tar.gz
tar -xzf "${COMPAT_RELEASE_DIR}/talm/talm-linux-amd64.tar.gz" \
  -C "${COMPAT_RELEASE_DIR}/talm" talm
release_files opentofu/opentofu v1.13.11 "${COMPAT_RELEASE_DIR}/tofu" \
  tofu_1.13.11_SHA256SUMS tofu_1.13.11_linux_amd64.tar.gz
tar -xzf "${COMPAT_RELEASE_DIR}/tofu/tofu_1.13.11_linux_amd64.tar.gz" \
  -C "${COMPAT_RELEASE_DIR}/tofu" tofu
chmod +x "${COMPAT_RELEASE_DIR}/talhelper/talhelper" \
  "${COMPAT_RELEASE_DIR}/talm/talm" "${COMPAT_RELEASE_DIR}/tofu/tofu"

mkdir -p "${COMPAT_RELEASE_DIR}/capi"
download https://github.com/kubernetes-sigs/cluster-api/releases/download/v1.10.10/clusterctl-linux-amd64 \
  "${COMPAT_RELEASE_DIR}/capi/clusterctl"
download https://github.com/kubernetes-sigs/kind/releases/download/v0.33.0/kind-linux-amd64 \
  "${COMPAT_RELEASE_DIR}/capi/kind"
# Digests published in the GitHub release asset metadata for these versions.
cat > "${COMPAT_RELEASE_DIR}/capi/selected.sha256" <<'EOF'
c80f6e7451355b34cca9f0ddf087bb4fa14a3fcef7833614b3d59e9b4b345036  clusterctl
aee6151561422756b764a4ae28e7f44cda5af5a9eead3cc9985112b1de8d8e0d  kind
EOF
(cd "${COMPAT_RELEASE_DIR}/capi" && sha256sum -c selected.sha256)
download https://dl.k8s.io/release/v1.36.0/bin/linux/amd64/kubectl "${COMPAT_RELEASE_DIR}/capi/kubectl"
download https://dl.k8s.io/release/v1.36.0/bin/linux/amd64/kubectl.sha256 "${COMPAT_RELEASE_DIR}/capi/kubectl.sha256"
checksum="$(cat "${COMPAT_RELEASE_DIR}/capi/kubectl.sha256")"
[[ "${checksum}" =~ ^[a-f0-9]{64}$ ]]
printf '%s  kubectl\n' "${checksum}" > "${COMPAT_RELEASE_DIR}/capi/selected.sha256"
(cd "${COMPAT_RELEASE_DIR}/capi" && sha256sum -c selected.sha256)
chmod +x "${COMPAT_RELEASE_DIR}/capi/clusterctl" "${COMPAT_RELEASE_DIR}/capi/kind" "${COMPAT_RELEASE_DIR}/capi/kubectl"
