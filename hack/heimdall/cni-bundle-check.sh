#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Creates a QEMU cluster with "talosctl cluster create qemu" on a host without
# CNI plugins and checks that talosctl downloaded the CNI bundle and then
# started the virtual machines (HeimdallOS/heimdall#32).
#
# Whether the nodes come up is reported but does not fail the check:
# "cluster create qemu" always boots with UEFI firmware, which stops in about
# half of the boots under nested virtualization on our runners (see
# heimdall-e2e-qemu.yaml), and the bundle is downloaded before any node starts.
#
# With CNI_BUNDLE_URL set, the script passes it with --cni-bundle-url and
# expects the download from that URL. Without it, talosctl uses its default
# URL, which points at the HeimdallOS release tag talosctl was built from
# (also for a build from a later commit), or at the latest release for a build
# with no release tag.
#
# talosctl runs as root with HOME in a directory of its own, so that the CNI
# plugins of other jobs in /root/.talos/cni do not hide a broken download.
#
# Usage: hack/heimdall/cni-bundle-check.sh <talosctl>
#
# Environment:
#   CNI_BUNDLE_URL  URL for --cni-bundle-url; ${ARCH} is replaced by talosctl
#   CHECK_HOME      HOME of talosctl (default /var/lib/heimdall-cni-check)
#   CLUSTER_NAME    cluster name (default cni-check)
#   NODE_VERSION    version of the node image from the image factory
#   K8S_VERSION     Kubernetes version that NODE_VERSION supports
#   RESULT_FILE     written with "passed" when every check passes

set -euo pipefail

TALOSCTL="$(realpath "${1:?usage: $0 <talosctl>}")"
CHECK_HOME="${CHECK_HOME:-/var/lib/heimdall-cni-check}"
CLUSTER_NAME="${CLUSTER_NAME:-cni-check}"
NODE_VERSION="${NODE_VERSION:-v1.14.8}"
K8S_VERSION="${K8S_VERSION:-1.37.1}"
RESULT_FILE="${RESULT_FILE:-}"
case "$(uname -m)" in
x86_64) ARCH=amd64 ;;
aarch64) ARCH=arm64 ;;
*) echo "unsupported host architecture $(uname -m)" >&2; exit 1 ;;
esac
LOG="$(mktemp)"

talosctl() {
  sudo env HOME="${CHECK_HOME}" "${TALOSCTL}" "$@"
}

destroy() {
  talosctl cluster destroy --provisioner qemu --name "${CLUSTER_NAME}" >/dev/null 2>&1 || true
}

trap 'destroy; rm -f "${LOG}"' EXIT

[[ -z "${RESULT_FILE}" ]] || rm -f "${RESULT_FILE}"

echo "+ talosctl version --client --short"
"${TALOSCTL}" version --client --short

echo "+ talosctl cluster create qemu --help | grep -- --cni-bundle-url"
"${TALOSCTL}" cluster create qemu --help | grep -- --cni-bundle-url

destroy
sudo rm -rf "${CHECK_HOME}"
sudo mkdir -p "${CHECK_HOME}"

args=(cluster create qemu
  --name "${CLUSTER_NAME}"
  --talos-version "${NODE_VERSION}"
  --kubernetes-version "${K8S_VERSION}"
  --controlplanes 1
  --workers 1)

if [[ -n "${CNI_BUNDLE_URL:-}" ]]; then
  args+=(--cni-bundle-url "${CNI_BUNDLE_URL}")
  expected_url="${CNI_BUNDLE_URL}"
else
  expected_url="$("${TALOSCTL}" cluster create qemu --help | sed -n 's/.*--cni-bundle-url.*(default "\(.*\)").*/\1/p')"
fi

expected_url="${expected_url//\$\{ARCH\}/${ARCH}}"

echo "+ ls ${CHECK_HOME}/.talos/cni/bin"
sudo ls "${CHECK_HOME}/.talos/cni/bin" 2>&1 || true

echo "+ talosctl ${args[*]}"
created=true
timeout 20m sudo env HOME="${CHECK_HOME}" "${TALOSCTL}" "${args[@]}" 2>&1 | tee "${LOG}" || created=false

echo "+ grep 'downloading CNI bundle'"
if ! grep -F "downloading CNI bundle from \"${expected_url}\"" "${LOG}"; then
  echo "talosctl did not download the CNI bundle from ${expected_url}" >&2
  exit 1
fi

echo "+ ls ${CHECK_HOME}/.talos/cni/bin"
sudo ls "${CHECK_HOME}/.talos/cni/bin"

for plugin in bridge firewall static tc-redirect-tap; do
  if ! sudo test -x "${CHECK_HOME}/.talos/cni/bin/${plugin}"; then
    echo "the CNI plugin ${plugin} is missing after the download" >&2
    exit 1
  fi
done

if ! grep -q "creating worker nodes" "${LOG}"; then
  echo "talosctl did not start the virtual machines after the download" >&2
  exit 1
fi

[[ -z "${RESULT_FILE}" ]] || echo passed > "${RESULT_FILE}"

if [[ "${created}" == true ]]; then
  echo "+ talosctl cluster show --provisioner qemu --name ${CLUSTER_NAME}"
  talosctl cluster show --provisioner qemu --name "${CLUSTER_NAME}"
  echo "the CNI bundle was downloaded from ${expected_url} and the cluster is healthy"
else
  echo "the CNI bundle was downloaded from ${expected_url} and the virtual machines started; the nodes did not come up in time, see the log above"
fi
