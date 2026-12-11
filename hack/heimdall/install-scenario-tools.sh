#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Installs what the scenario runner needs on a CI runner besides talosctl:
# kubectl into a directory, verified against a pinned SHA-256 checksum, and
# the QEMU, nftables and iproute2 packages if the runner lacks them.
#
# Usage: hack/heimdall/install-scenario-tools.sh <bin-dir>

set -euo pipefail

# kubectl matches the default Kubernetes version of the clusters
# (DefaultKubernetesVersion in pkg/machinery/constants).
KUBECTL_VERSION="${KUBECTL_VERSION:-v1.38.0-rc.1}"
KUBECTL_SHA256="${KUBECTL_SHA256:-2bc46f7df7e0d0ddde86e2cbed3cd9004b0d054c03caffe4419049de5f2999f3}"

BIN_DIR="${1:?usage: $0 <bin-dir>}"
mkdir -p "${BIN_DIR}"

if [[ "$(uname -m)" != "x86_64" ]]; then
  echo "install-scenario-tools: no pinned kubectl checksum for $(uname -m); add one to this script" >&2
  exit 1
fi

curl -fsSL --retry 5 -o "${BIN_DIR}/kubectl" "https://dl.k8s.io/release/${KUBECTL_VERSION}/bin/linux/amd64/kubectl"
echo "${KUBECTL_SHA256}  ${BIN_DIR}/kubectl" | sha256sum -c -
chmod +x "${BIN_DIR}/kubectl"

missing=()
command -v qemu-system-x86_64 >/dev/null || missing+=(qemu-system-x86)
command -v qemu-img >/dev/null || missing+=(qemu-utils)
command -v nft >/dev/null || missing+=(nftables)
command -v tc >/dev/null || missing+=(iproute2)

if (( ${#missing[@]} )); then
  sudo apt-get update
  sudo apt-get install -y --no-install-recommends "${missing[@]}"
fi

sudo chmod 666 /dev/kvm
