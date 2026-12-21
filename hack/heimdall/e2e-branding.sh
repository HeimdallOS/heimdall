#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Record the OS identity on the integration cluster, then run the node API checks.
set -euo pipefail

TALOSCTL="${PWD}/_out/talosctl-linux-amd64"
KUBECTL="${KUBECTL:-kubectl}"
NODE="$("${KUBECTL}" get nodes -l node-role.kubernetes.io/control-plane -o jsonpath='{.items[0].status.addresses[?(@.type=="InternalIP")].address}')"
[[ -n "${NODE}" ]] || { echo "branding: no control plane address found" >&2; exit 1; }

os_release="$("${TALOSCTL}" -n "${NODE}" read /etc/os-release)"
grep -Fx 'NAME="HeimdallOS"' <<<"${os_release}"
grep -Fx 'ID_LIKE=talos' <<<"${os_release}"
kubelet="$("${TALOSCTL}" -n "${NODE}" get kubeletspec -o jsonpath='{.spec.image}')"
[[ "${kubelet}" == ghcr.io/siderolabs/kubelet:* ]] || {
  echo "branding: expected the upstream kubelet image, got ${kubelet}" >&2
  exit 1
}

if [[ "${1:-}" == --capture ]]; then
  echo '$ talosctl read /etc/os-release'
  printf '%s\n' "${os_release}"
  echo '$ talosctl get kubeletspec -o jsonpath={.spec.image}'
  printf '%s\n' "${kubelet}"
  echo '$ talosctl version'
  "${TALOSCTL}" -n "${NODE}" version
  exit 0
fi

mkdir -p /tmp/e2e
asciinema rec --quiet --overwrite --cols 120 --rows 30 \
  --command "bash hack/heimdall/e2e-branding.sh --capture" /tmp/e2e/branding.cast
exec hack/heimdall/e2e-nodeapi.sh
