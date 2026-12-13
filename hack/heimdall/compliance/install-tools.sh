#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Installs the tools the compliance workflow runs against a cluster: kubectl,
# Sonobuoy and Kubescape. Every download is checked against a pinned SHA-256
# checksum. kube-bench runs inside the cluster from a pinned image, so it is
# not installed here; its version is pinned in kube-bench.sh.
#
# Usage: hack/heimdall/compliance/install-tools.sh <bin-dir>

set -euo pipefail

KUBECTL_VERSION="${KUBECTL_VERSION:-v1.38.0-rc.1}"
KUBECTL_SHA256="2bc46f7df7e0d0ddde86e2cbed3cd9004b0d054c03caffe4419049de5f2999f3"
SONOBUOY_VERSION="0.57.6"
SONOBUOY_SHA256="eb770597eb2ea24e3c17f2dce846f7bd3c94e109c5cc180a77b3bfbcbd9d4e3e"
KUBESCAPE_VERSION="4.0.21"
KUBESCAPE_SHA256="7a997a0d46ea37f83fa33d318e615721f569f3721b36a96f7f2c0254b6570fae"

BIN_DIR="${1:?usage: $0 <bin-dir>}"
mkdir -p "${BIN_DIR}"

if [[ "$(uname -m)" != "x86_64" ]]; then
  echo "install-tools: checksums are pinned for x86_64 only, not for $(uname -m)" >&2
  exit 1
fi

WORK_DIR="$(mktemp -d)"
trap 'rm -rf "${WORK_DIR}"' EXIT

download() {
  local url="$1" sha256="$2" file
  file="${WORK_DIR}/$(basename "$1")"

  curl -fsSL -o "${file}" "${url}"
  echo "${sha256}  ${file}" | sha256sum -c - >&2
  echo "${file}"
}

install -m 0755 "$(download "https://dl.k8s.io/release/${KUBECTL_VERSION}/bin/linux/amd64/kubectl" "${KUBECTL_SHA256}")" "${BIN_DIR}/kubectl"

tar -xzf "$(download "https://github.com/vmware-tanzu/sonobuoy/releases/download/v${SONOBUOY_VERSION}/sonobuoy_${SONOBUOY_VERSION}_linux_amd64.tar.gz" "${SONOBUOY_SHA256}")" \
  -C "${BIN_DIR}" sonobuoy

install -m 0755 "$(download "https://github.com/kubescape/kubescape/releases/download/v${KUBESCAPE_VERSION}/kubescape_${KUBESCAPE_VERSION}_linux_amd64" "${KUBESCAPE_SHA256}")" "${BIN_DIR}/kubescape"

tar -xzf "$(download "https://github.com/kubernetes-sigs/hydrophone/releases/download/v0.8.0/hydrophone_Linux_x86_64.tar.gz" "873f75a701d22f0f59c62fd0153101e7a37155984bf497ae035eab226949bdf4")" \
  -C "${BIN_DIR}" hydrophone

"${BIN_DIR}/kubectl" version --client
"${BIN_DIR}/sonobuoy" version --short
"${BIN_DIR}/kubescape" version
