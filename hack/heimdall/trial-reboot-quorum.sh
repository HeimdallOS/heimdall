#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Trial branch only: reboots control plane nodes through the node API on a cluster with three of them.
set -euo pipefail

KUBECTL="${KUBECTL:-kubectl}"
WORK="$(mktemp -d)"

fail() { echo "trial-reboot-quorum: FAIL: $*" >&2; exit 1; }
kubectl() { "${KUBECTL}" --request-timeout=60s "$@"; }
boot_id() { kubectl get node "$1" -o jsonpath='{.status.nodeInfo.bootID}' 2>/dev/null || true; }

# reboot <node> [more spec lines]
reboot() {
  printf 'apiVersion: node.heimdallos.dev/v1alpha1\nkind: Reboot\nmetadata:\n  generateName: reboot-\nspec:\n  nodeName: %s\n%s' "$1" "${2:-}" > "${WORK}/reboot.yaml"
  echo "\$ kubectl create -f - <<< '$(tail -n +6 "${WORK}/reboot.yaml" | tr '\n' ' ')'"
  kubectl create -f "${WORK}/reboot.yaml" -o jsonpath='{.metadata.name} {.status.phase} {.status.message}{"\n"}' 2>&1
}

# back <node> <old boot id>: waits until the node runs with another boot ID and is ready
back() {
  local current
  for _ in $(seq 1 180); do
    current="$(boot_id "$1")"
    [[ -n "${current}" && "${current}" != "$2" ]] && { kubectl wait --for=condition=Ready "node/$1" --timeout=50s && return 0; }
    sleep 5
  done
  fail "$1 did not come back"
}

mapfile -t CPS < <(kubectl get nodes -l node-role.kubernetes.io/control-plane -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}')
[[ "${#CPS[@]}" -eq 3 ]] || fail "expected three control plane nodes, got ${CPS[*]}"
kubectl wait --for=condition=Available apiservice/v1alpha1.node.heimdallos.dev --timeout=50s

echo "==> one node may reboot, a second one has to wait"
first="$(boot_id "${CPS[2]}")"; second="$(boot_id "${CPS[1]}")"
reboot "${CPS[2]}" || fail "the first reboot was refused"
for _ in 1 2 3 4 5; do
  # the request can land on the node that is going down, so other errors get another try
  if out="$(reboot "${CPS[1]}")"; then echo "${out}"; fail "the second reboot must be refused"; fi
  echo "${out}"
  [[ "${out}" == *allowQuorumLoss* ]] && break
  sleep 1
done
[[ "${out}" == *"spec.allowQuorumLoss: Forbidden: refusing to reboot"* ]] || fail "the refusal does not name the field"
[[ "${out}" != *talosctl* ]] || fail "the refusal sends a kubectl user to talosctl"
back "${CPS[2]}" "${first}"
[[ "$(boot_id "${CPS[1]}")" == "${second}" ]] || fail "the refused node rebooted"

echo "==> the first node is back, so the second one may reboot now"
for i in $(seq 1 24); do reboot "${CPS[1]}" && break; [[ "${i}" -lt 24 ]] || fail "the reboot is still refused"; sleep 5; done
back "${CPS[1]}" "${second}"

echo "==> with allowQuorumLoss two nodes reboot at once"
a="$(boot_id "${CPS[2]}")"; b="$(boot_id "${CPS[1]}")"
for i in $(seq 1 24); do reboot "${CPS[2]}" && break; [[ "${i}" -lt 24 ]] || fail "the reboot is still refused"; sleep 5; done
reboot "${CPS[1]}" $'  allowQuorumLoss: true\n' || fail "allowQuorumLoss did not help"
back "${CPS[2]}" "${a}"
back "${CPS[1]}" "${b}"
echo "trial-reboot-quorum: PASS"
