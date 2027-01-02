#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
set -euo pipefail

: "${TALOSCTL:?Set TALOSCTL to the HeimdallOS client binary}"
: "${COMPAT_ASSETS:?Set COMPAT_ASSETS to the verified release assets directory}"
config="$(realpath "${1:?machine configuration is required}")"
fixture="${2:?fixture name is required}"
[[ "${fixture}" =~ ^[a-z0-9-]+$ ]] || exit 2
work="$(mktemp -d "${TMPDIR:-/tmp}/heimdall-compat-node.XXXXXX")"
# QEMU Unix sockets include both the cluster and node names (108-byte limit).
name="w3c-${fixture:0:12}"
cleanup() {
  local result=$?
  trap - EXIT
  if [[ -d "${work}/state/${name}" ]] && ! timeout 120 "${TALOSCTL}" cluster destroy --name "${name}" --state "${work}/state"; then
    echo "::error::Could not destroy ${name}; state remains at ${work}"
    exit 1
  fi
  rm -rf "${work}"
  exit "${result}"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
cd "${work}"
"${TALOSCTL}" cluster create dev --provisioner qemu --name "${name}" \
  --talos-version v1.13.13 \
  --state "${work}/state" --talosconfig "${work}/talosconfig" \
  --cni-bin-path "${work}/cni/bin" --cni-conf-dir "${work}/cni/conf" \
  --cni-cache-dir "${work}/cni/cache" \
  --controlplanes 1 --workers 0 --cpus 2 --memory "${COMPAT_MEMORY:-2048}" --disk 8192 \
  --disk-preallocate=false --cidr 172.28.70.0/24 --with-uefi=false \
  --with-bootloader=false --with-cluster-discovery=false \
  --skip-injecting-config --with-apply-config=false --wait=false --skip-kubeconfig \
  --vmlinuz-path "${COMPAT_ASSETS}/vmlinuz-amd64" \
  --initrd-path "${COMPAT_ASSETS}/initramfs-amd64.xz" \
  --cni-bundle-url "${COMPAT_ASSETS}/talosctl-cni-bundle-amd64.tar.gz"
ready=false
for ((attempt=0; attempt<60; attempt++)); do
  if timeout 5 "${TALOSCTL}" --nodes 172.28.70.2 version --insecure >/dev/null 2>&1; then
    ready=true
    break
  fi
  sleep 2
done
if [[ "${ready}" != true ]]; then
  echo "Node did not enter maintenance mode" >&2
  # No machine configuration has been applied at this point.
  tail -n 80 "${work}/state/${name}/${name}-controlplane-1.log" >&2 || true
  exit 1
fi
if [[ -n "${COMPAT_NODE_ACTION:-}" ]]; then
  "${COMPAT_NODE_ACTION}" "${config}" "${fixture}"
else
  timeout 30 "${TALOSCTL}" --nodes 172.28.70.2 apply-config --insecure --file "${config}"
fi
printf 'COMPAT_ACCEPTED %s\n' "${fixture}"
