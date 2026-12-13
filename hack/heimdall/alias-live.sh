#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
# Exercise the alias on a cluster created by the released upstream client.
# This is deliberately not the alias-only first-cluster acceptance test.
set -euo pipefail

: "${ALIAS:?Set ALIAS to the candidate alias binary}"
: "${UPSTREAM_TALOSCTL:?Set UPSTREAM_TALOSCTL to the released upstream binary}"
: "${ALIAS_ASSETS:?Set ALIAS_ASSETS to verified kernel/initramfs/CNI assets}"
: "${ALIAS_LIVE_OUT:?Set ALIAS_LIVE_OUT to the recording directory}"

if [[ "${1:-}" == --check ]]; then
  set -x
  kubectl wait --for=condition=Available apiservice/v1alpha1.node.heimdallos.dev --timeout=300s
  worker="$(kubectl get nodes -l '!node-role.kubernetes.io/control-plane' -o jsonpath='{.items[0].metadata.name}')"
  controlplane="$(kubectl get nodes -l node-role.kubernetes.io/control-plane -o jsonpath='{.items[0].metadata.name}')"
  test -n "${worker}"
  test -n "${controlplane}"
  "${ALIAS}" config contexts
  "${ALIAS}" config context
  "${ALIAS}" get nodeinfos
  "${ALIAS}" get disks -n "${worker}"
  "${ALIAS}" services -n "${worker}"
  "${ALIAS}" etcd members
  "${ALIAS}" logs kubelet -n "${worker}" --tail 5
  "${ALIAS}" reset -n "${worker}" --confirm-node-name "${worker}" --dry-run
  if "${ALIAS}" reset -n "${worker}"; then
    echo 'Reset accepted without confirmation' >&2
    exit 1
  fi
  "${UPSTREAM_TALOSCTL}" -n 172.28.81.2 version
  "${UPSTREAM_TALOSCTL}" -n 172.28.81.2 health --wait-timeout 5m
  "${UPSTREAM_TALOSCTL}" -n 172.28.81.3 logs kubelet --tail 5
  "${ALIAS}" reset -n "${worker}" --confirm-node-name "${worker}" --graceful=false
  printf 'ALIAS_LIVE_PASS\n'
  exit
fi

work="$(mktemp -d /tmp/w3-alias-live.XXXXXX)"
name="w3-alias-${GITHUB_RUN_ID:-manual}"
export HOME="${work}/home"
export TALOSCONFIG="${work}/talosconfig"
export KUBECONFIG="${HOME}/.kube/config"
mkdir -p "${HOME}" "${ALIAS_LIVE_OUT}"
cleanup() {
  result=$?
  trap - EXIT
  if ! timeout 120 "${UPSTREAM_TALOSCTL}" cluster destroy --name "${name}" --state "${work}/state"; then
    echo "::error::Cleanup failed; preserve ${work} to destroy ${name}" >&2
    exit 1
  fi
  rm -rf "${work}"
  exit "${result}"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

cat > "${work}/discovery.yaml" <<'EOF'
apiVersion: v1alpha1
kind: DiscoveryServiceConfig
name: default
$patch: delete
EOF

"${UPSTREAM_TALOSCTL}" cluster create dev --name "${name}" \
  --state "${work}/state" --talosconfig "${TALOSCONFIG}" \
  --controlplanes 1 --workers 1 --cpus 2 --cpus-workers 2 \
  --memory 4096 --memory-workers 2048 --disk 8192 --disk-preallocate=false \
  --cidr 172.28.81.0/24 --with-uefi=false \
  --config-patch "@${work}/discovery.yaml" \
  --install-image ghcr.io/heimdallos/installer:v1.15.0-heimdall.1 \
  --vmlinuz-path "${ALIAS_ASSETS}/vmlinuz-amd64" \
  --initrd-path "${ALIAS_ASSETS}/initramfs-amd64.xz" \
  --cni-bundle-url "${ALIAS_ASSETS}/talosctl-cni-bundle-amd64.tar.gz"

# asciinema 2 does not propagate the recorded command's status. Store it separately.
export ALIAS_LIVE_SCRIPT="$(realpath "$0")"
export ALIAS_LIVE_STATUS="${work}/status"
python3 -m asciinema rec --overwrite --idle-time-limit 2 \
  --command 'bash "$ALIAS_LIVE_SCRIPT" --check; printf "%s\n" "$?" > "$ALIAS_LIVE_STATUS"' \
  "${ALIAS_LIVE_OUT}/alias.cast"
test "$(cat "${ALIAS_LIVE_STATUS}")" = 0
