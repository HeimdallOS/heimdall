#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Checks the node.heimdallos.dev API on a running cluster with nothing but
# kubectl: reading node state, reading a service log, the safety rules of
# resets, Kubernetes RBAC for a restricted service account, a reboot, the
# audit log entry the reset requests leave, and, when NODEAPI_UPGRADE_IMAGE
# names an installer image, the upgrade of a worker and the control plane node
# (e2e-nodeapi-upgrade.sh, recorded to NODEAPI_UPGRADE_CAST).
#
# hack/test/e2e-qemu.sh runs it after the integration tests when WITH_TEST
# names it. It needs KUBECONFIG and KUBECTL; TALOSCTL and TALOSCONFIG are used
# only to read the audit log of kube-apiserver.
#
# Every command and its output is written to NODEAPI_TRANSCRIPT, which the
# workflow keeps, so that the documentation shows real output.

set -euo pipefail

KUBECTL="${KUBECTL:-kubectl}"
TRANSCRIPT="${NODEAPI_TRANSCRIPT:-/tmp/e2e/nodeapi-transcript.txt}"
WORK="$(mktemp -d)"
GROUP="node.heimdallos.dev"

mkdir -p "$(dirname "${TRANSCRIPT}")"
: > "${TRANSCRIPT}"

fail() {
  echo "e2e-nodeapi: FAIL: $*" >&2
  exit 1
}

# run prints a command and its output to the log and the transcript, and fails when it fails.
run() {
  echo "\$ $*" | tee -a "${TRANSCRIPT}"
  local out
  if ! out="$("$@" 2>&1)"; then
    echo "${out}" | tee -a "${TRANSCRIPT}"
    fail "command failed: $*"
  fi
  echo "${out}" | tee -a "${TRANSCRIPT}"
  echo | tee -a "${TRANSCRIPT}"
  LAST="${out}"
}

# refused runs a command which must fail with a message containing the expected text.
refused() {
  local expected="$1"
  shift
  echo "\$ $*" | tee -a "${TRANSCRIPT}"
  local out
  if out="$("$@" 2>&1)"; then
    echo "${out}" | tee -a "${TRANSCRIPT}"
    fail "command succeeded, but it must be refused: $*"
  fi
  echo "${out}" | tee -a "${TRANSCRIPT}"
  echo | tee -a "${TRANSCRIPT}"
  [[ "${out}" == *"${expected}"* ]] || fail "the refusal does not say \"${expected}\""
}

kubectl() {
  "${KUBECTL}" "$@"
}

echo "e2e-nodeapi: waiting for the APIService of ${GROUP}"
for _ in $(seq 1 60); do
  if kubectl get apiservice "v1alpha1.${GROUP}" >/dev/null 2>&1; then
    break
  fi
  sleep 5
done
kubectl wait --for=condition=Available "apiservice/v1alpha1.${GROUP}" --timeout=300s

CONTROLPLANE="$(kubectl get nodes -l node-role.kubernetes.io/control-plane -o jsonpath='{.items[0].metadata.name}')"
WORKER="$(kubectl get nodes -l '!node-role.kubernetes.io/control-plane' -o jsonpath='{.items[0].metadata.name}')"
NODES="$(kubectl get nodes --no-headers | wc -l)"

[[ -n "${CONTROLPLANE}" && -n "${WORKER}" ]] || fail "the cluster needs a control plane node and a worker"

# Reading node state.
run kubectl api-resources --api-group="${GROUP}" --sort-by=name -o name
[[ "${LAST}" == *"nodeinfos.${GROUP}"* && "${LAST}" == *"resets.${GROUP}"* && "${LAST}" == *"upgrades.${GROUP}"* ]] || fail "discovery does not list nodeinfos, resets and upgrades"

run kubectl get nodeinfos
[[ "$(kubectl get nodeinfos --no-headers | wc -l)" -eq "${NODES}" ]] || fail "kubectl get nodeinfos does not list every node"
[[ "$(kubectl get nodeinfo "${WORKER}" -o jsonpath='{.status.ready}')" == "true" ]] || fail "the worker does not report ready"

run kubectl get nodeservices -l "${GROUP}/name=${WORKER}"
[[ "${LAST}" == *"${WORKER}.kubelet"* ]] || fail "the worker does not list kubelet"

run kubectl get links -l "${GROUP}/name=${WORKER}"
run kubectl get addresses
run kubectl get routes -l "${GROUP}/name=${WORKER}"
run kubectl get disks
run kubectl get volumestatuses -l "${GROUP}/name=${WORKER}"
run kubectl get etcdmembers
[[ "${LAST}" == *"${CONTROLPLANE}"* ]] || fail "the etcd members do not include the control plane node"

# Reading a service log through the log subresource.
run kubectl get --raw "/apis/${GROUP}/v1alpha1/nodeservices/${WORKER}.kubelet/log?tailLines=5"
[[ -n "${LAST}" ]] || fail "the kubelet log of the worker is empty"

# A reset without confirmation is refused by the node, whatever client sends it.
cat > "${WORK}/reset.yaml" <<EOF
apiVersion: ${GROUP}/v1alpha1
kind: Reset
metadata:
  name: reset-${WORKER}
spec:
  nodeName: ${WORKER}
EOF
run cat "${WORK}/reset.yaml"
refused "spec.confirmNodeName: Required value" kubectl create -f "${WORK}/reset.yaml"

# Resetting the only control plane node of a cluster with workers destroys etcd: refused.
cat > "${WORK}/reset-controlplane.yaml" <<EOF
apiVersion: ${GROUP}/v1alpha1
kind: Reset
metadata:
  name: reset-${CONTROLPLANE}
spec:
  nodeName: ${CONTROLPLANE}
  confirmNodeName: ${CONTROLPLANE}
EOF
refused "spec.allowQuorumLoss" kubectl create -f "${WORK}/reset-controlplane.yaml" --dry-run=server

# With the confirmation, a server-side dry run says what the reset would wipe.
cat > "${WORK}/reset-confirmed.yaml" <<EOF
apiVersion: ${GROUP}/v1alpha1
kind: Reset
metadata:
  name: reset-${WORKER}
spec:
  nodeName: ${WORKER}
  confirmNodeName: ${WORKER}
EOF
run kubectl create -f "${WORK}/reset-confirmed.yaml" --dry-run=server -o jsonpath='{.status.phase}{"\n"}{.status.wipes}{"\n"}'
[[ "${LAST}" == DryRun* ]] || fail "the dry run of a confirmed reset was not accepted"

# Kubernetes RBAC: a service account bound to the reader role reads nodes and may not reset them.
kubectl delete clusterrolebinding e2e-node-reader --ignore-not-found >/dev/null
kubectl delete serviceaccount -n default node-reader --ignore-not-found >/dev/null
run kubectl create serviceaccount -n default node-reader
run kubectl create clusterrolebinding e2e-node-reader --clusterrole="${GROUP}:reader" --serviceaccount=default:node-reader
READER="system:serviceaccount:default:node-reader"
run kubectl get nodeinfos --as="${READER}"
refused "no" kubectl auth can-i create "resets.${GROUP}" --as="${READER}"
refused "no" kubectl auth can-i create "upgrades.${GROUP}" --as="${READER}"
refused "is forbidden" kubectl create -f "${WORK}/reset-confirmed.yaml" --dry-run=server --as="${READER}"
refused "is forbidden" kubectl create -f "${WORK}/reset-confirmed.yaml" --as="${READER}"

# An upgrade to an image that the registry does not have is refused with the error of the node.
if [[ -n "${NODEAPI_UPGRADE_IMAGE:-}" ]]; then
  cat > "${WORK}/upgrade-missing.yaml" <<EOF
apiVersion: ${GROUP}/v1alpha1
kind: Upgrade
metadata:
  generateName: upgrade-
spec:
  nodeName: ${WORKER}
  image: ${NODEAPI_UPGRADE_IMAGE%:*}:does-not-exist
EOF
  run cat "${WORK}/upgrade-missing.yaml"
  refused "refused the upgrade" kubectl create -f "${WORK}/upgrade-missing.yaml"
fi

# A reboot through the API: the worker comes back with a new boot ID.
BOOT_ID="$(kubectl get node "${WORKER}" -o jsonpath='{.status.nodeInfo.bootID}')"
cat > "${WORK}/reboot.yaml" <<EOF
apiVersion: ${GROUP}/v1alpha1
kind: Reboot
metadata:
  generateName: reboot-
spec:
  nodeName: ${WORKER}
EOF
run kubectl create -f "${WORK}/reboot.yaml" -o jsonpath='{.metadata.name} {.status.phase}{"\n"}'

for _ in $(seq 1 120); do
  current="$(kubectl get node "${WORKER}" -o jsonpath='{.status.nodeInfo.bootID}' 2>/dev/null || true)"
  if [[ -n "${current}" && "${current}" != "${BOOT_ID}" ]]; then
    break
  fi
  sleep 5
done
[[ "${current}" != "${BOOT_ID}" ]] || fail "the worker did not reboot"
kubectl wait --for=condition=Ready "node/${WORKER}" --timeout=600s
run kubectl get nodeinfo "${WORKER}"

# Audit: kube-apiserver records who asked for a reset.
if [[ -n "${TALOSCTL:-}" ]]; then
  CP_IP="$(kubectl get node "${CONTROLPLANE}" -o jsonpath='{.status.addresses[?(@.type=="InternalIP")].address}')"
  audit="$("${TALOSCTL}" -n "${CP_IP}" read /var/log/audit/kube/kube-apiserver.log | grep "\"resource\":\"resets\"" | grep "${READER}" | tail -1 || true)"
  [[ -n "${audit}" ]] || fail "the audit log of kube-apiserver has no entry for the refused reset"
  echo "\$ talosctl read /var/log/audit/kube/kube-apiserver.log | grep resets | tail -1" >> "${TRANSCRIPT}"
  echo "${audit}" >> "${TRANSCRIPT}"
fi

kubectl delete clusterrolebinding e2e-node-reader >/dev/null
kubectl delete serviceaccount -n default node-reader >/dev/null
rm -rf "${WORK}"

# Upgrades through the API, last, because they reboot both nodes into another version.
if [[ -n "${NODEAPI_UPGRADE_IMAGE:-}" ]]; then
  cast="${NODEAPI_UPGRADE_CAST:-/tmp/e2e/nodeapi-upgrade.cast}"
  export NODEAPI_UPGRADE_RESULT="${NODEAPI_UPGRADE_RESULT:-/tmp/e2e/nodeapi-upgrade.result}"
  export KUBECTL

  asciinema rec --quiet --overwrite --cols 120 --rows 36 \
    --command "hack/heimdall/e2e-nodeapi-upgrade.sh" "${cast}"

  result="$(cat "${NODEAPI_UPGRADE_RESULT}" 2>/dev/null || true)"
  [[ "${result}" == PASS ]] || fail "the upgrade through the API failed: ${result:-no result was written}"
fi

echo "e2e-nodeapi: PASS"
