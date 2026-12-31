#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Checks the thin talosctl of HeimdallOS (cmd/heimdall-talosctl) on a running cluster: each
# old command it translates must print the kubectl command that does the same and return what
# the node API returns, and each command it cannot translate must be refused with a reason
# before anything is sent. The reset is a server-side dry run, so the cluster does not change.
#
# hack/heimdall/e2e-nodeapi.sh runs it with KUBECONFIG and KUBECTL set. ALIAS names the
# binary, _out/talosctl-alias-linux-amd64 by default. Every command and its output is written
# to ALIAS_TRANSCRIPT, which the workflow keeps for the documentation; PASS is written to
# ALIAS_RESULT at the end, because a recorder that runs the script does not return its exit code.
#
# Usage: hack/heimdall/e2e-talosctl-alias.sh CONTROL_PLANE_NODE WORKER_NODE

set -euo pipefail

CONTROLPLANE="${1:?the name of a control plane node is required}"
WORKER="${2:?the name of a worker node is required}"
ALIAS="${ALIAS:-${PWD}/_out/talosctl-alias-linux-amd64}"
KUBECTL="${KUBECTL:-kubectl}"
TRANSCRIPT="${ALIAS_TRANSCRIPT:-/tmp/e2e/talosctl-alias-transcript.txt}"
RESULT="${ALIAS_RESULT:-/tmp/e2e/talosctl-alias.result}"

[[ -x "${ALIAS}" ]] || { echo "e2e-talosctl-alias: FAIL: ${ALIAS} is missing; build it with make talosctl-alias-linux-amd64" >&2; exit 1; }

# The alias runs kubectl from PATH.
if [[ "${KUBECTL}" == */* ]]; then
  PATH="$(dirname "$(realpath "${KUBECTL}")"):${PATH}"
fi

mkdir -p "$(dirname "${TRANSCRIPT}")"
: > "${TRANSCRIPT}"

fail() {
  echo "e2e-talosctl-alias: FAIL: $*" >&2
  exit 1
}

# run prints a talosctl command and its output, which starts with the kubectl command the
# alias runs, and fails when it fails.
run() {
  echo "\$ talosctl $*" | tee -a "${TRANSCRIPT}"
  if ! LAST="$("${ALIAS}" "$@" 2>&1)"; then
    echo "${LAST}" | tee -a "${TRANSCRIPT}"
    fail "talosctl $* failed"
  fi
  printf '%s\n\n' "${LAST}" | tee -a "${TRANSCRIPT}"
  local first
  first="$(head -n 1 <<<"${LAST}")"
  [[ "${first}" == kubectl* || "${first}" == *" | kubectl "* ]] || fail "talosctl $* did not print the kubectl command first"
}

# refused runs a talosctl command which must fail with a message containing the expected text
# and must not run kubectl.
refused() {
  local expected="$1"
  shift
  echo "\$ talosctl $*" | tee -a "${TRANSCRIPT}"
  if LAST="$("${ALIAS}" "$@" 2>&1)"; then
    echo "${LAST}" | tee -a "${TRANSCRIPT}"
    fail "talosctl $* succeeded, but it must be refused"
  fi
  printf '%s\n\n' "${LAST}" | tee -a "${TRANSCRIPT}"
  [[ "${LAST}" == *"${expected}"* ]] || fail "the refusal of talosctl $* does not say \"${expected}\""
  [[ "${LAST}" != kubectl* ]] || fail "talosctl $* ran kubectl before it was refused"
}

run get disks -n "${WORKER}"
[[ "${LAST}" == *"${WORKER}."* ]] || fail "the disks of ${WORKER} are not listed"

run services -n "${WORKER}"
[[ "${LAST}" == *"${WORKER}.kubelet"* ]] || fail "the services of ${WORKER} do not include kubelet"

run get links lo -n "${WORKER}" -o jsonpath='{.metadata.name}'
[[ "${LAST}" == *"${WORKER}.lo"* ]] || fail "the link lo of ${WORKER} is not returned"

run etcd members
[[ "${LAST}" == *"${CONTROLPLANE}"* ]] || fail "the etcd members do not include ${CONTROLPLANE}"

run logs kubelet -n "${WORKER}" --tail 5
[[ "$(wc -l <<<"${LAST}")" -ge 2 ]] || fail "the kubelet log of ${WORKER} is empty"

run reset -n "${WORKER}" --confirm-node-name "${WORKER}" --dry-run
[[ "${LAST}" == *'"phase":"DryRun"'* ]] || fail "the dry run of a reset of ${WORKER} did not return the DryRun phase"

# upgrade-k8s becomes a KubernetesUpgrade; a dry run to the version the cluster runs changes
# nothing. --endpoint becomes spec.endpoint, the endpoint the upgrade reaches the cluster through.
K8S_VERSION="$("${KUBECTL}" version -o json | jq -r '.serverVersion.gitVersion' | sed 's/^v//')"
K8S_ENDPOINT="$("${KUBECTL}" config view --minify -o jsonpath='{.clusters[0].cluster.server}')"
run upgrade-k8s --to "${K8S_VERSION}" --dry-run
[[ "${LAST}" == *'"phase":"DryRun"'* ]] || fail "the dry run of upgrade-k8s did not return the DryRun phase"
run upgrade-k8s --to "${K8S_VERSION}" --dry-run --endpoint "${K8S_ENDPOINT}"
[[ "${LAST}" == *"\"endpoint\":\"${K8S_ENDPOINT}\""* ]] || fail "upgrade-k8s --endpoint did not set spec.endpoint"
[[ "${LAST}" == *'"phase":"DryRun"'* ]] || fail "the dry run of upgrade-k8s through ${K8S_ENDPOINT} did not return the DryRun phase"

refused "confirm-node-name=${WORKER}" reset -n "${WORKER}"
refused "full talosctl" bootstrap
refused "IP address" get links -n 10.5.0.2
refused "KUBECONFIG" services --talosconfig /dev/null

echo "e2e-talosctl-alias: PASS"
echo PASS > "${RESULT}"
