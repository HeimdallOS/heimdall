#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Checks the node.heimdallos.dev API on a running cluster with nothing but
# kubectl: reading node state, reading a service log, the safety rules of
# resets, Kubernetes RBAC for a restricted service account, the SELinux domain
# and the memory use of nodeapi, a reboot, the audit log entry the reset
# requests leave, Kubernetes upgrades with kubectl and with the thin talosctl,
# one of them canceled (e2e-nodeapi-kubernetes-upgrade.sh, recorded to
# /tmp/e2e/kubernetes-upgrade.cast), and, when
# NODEAPI_UPGRADE_IMAGE names an installer image, the
# upgrade of a worker and the control plane node (e2e-nodeapi-upgrade.sh,
# recorded to NODEAPI_UPGRADE_CAST).
#
# hack/test/e2e-qemu.sh runs it after the integration tests when WITH_TEST
# names it. It needs KUBECONFIG and KUBECTL; TALOSCTL and TALOSCONFIG are used
# only to read the audit logs and the cgroup of nodeapi.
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

# node_ip prints the address of a node, by which talosctl reaches it.
node_ip() {
  kubectl get node "$1" -o jsonpath='{.status.addresses[?(@.type=="InternalIP")].address}'
}

# nodeapi_cgroup prints a file of the cgroup nodeapi runs in on the node with the address.
nodeapi_cgroup() {
  "${TALOSCTL}" -n "$1" read "/sys/fs/cgroup/system/nodeapi/$2"
}

# check_selinux fails when the node logged an SELinux denial for nodeapi. The nodes run in
# permissive mode, where the kernel logs what a node with enforcing=1 would refuse. Denials of
# pods that look at the process are expected, so only host domains count.
check_selinux() {
  local log denials
  log="$("${TALOSCTL}" -n "$2" logs auditd)"
  [[ -n "${log}" ]] || fail "the audit log of $1 is empty, so it cannot show SELinux denials"
  denials="$(grep -E 'avc: +denied .*scontext=system_u:system_r:(nodeapi_t|init_t|unconfined_service_t):' <<<"${log}" | grep nodeapi || true)"
  [[ -z "${denials}" ]] || fail "SELinux would refuse nodeapi on $1 in enforcing mode: ${denials}"
  echo "SELinux denials for nodeapi on $1: none" | tee -a "${TRANSCRIPT}"
}

# check_memory records the memory limit and the peak use of nodeapi, and fails when it ran out.
check_memory() {
  local max peak events
  max="$(nodeapi_cgroup "$2" memory.max)"
  peak="$(nodeapi_cgroup "$2" memory.peak)"
  events="$(nodeapi_cgroup "$2" memory.events)"
  echo "nodeapi on $1: peak memory ${peak} of ${max} bytes" | tee -a "${TRANSCRIPT}"
  grep -qx 'oom_kill 0' <<<"${events}" || fail "nodeapi on $1 ran out of memory: ${events}"
}

# watch_memory appends the peak memory use of nodeapi to a file until it is killed. The peak
# starts again from zero when the node reboots, so the samples keep the one from the upgrade.
watch_memory() {
  while sleep 2; do
    nodeapi_cgroup "$1" memory.peak 2>/dev/null || true
  done >> "$2"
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

# nodeapi has answered every kind of request by now, and tried to pull an installer image.
if [[ -n "${TALOSCTL:-}" ]]; then
  for node in "${CONTROLPLANE}" "${WORKER}"; do
    ip="$(node_ip "${node}")"
    check_selinux "${node}" "${ip}"
    check_memory "${node}" "${ip}"
  done
fi

# The thin talosctl translates the old commands into the same requests.
# asciinema does not return the exit code of the command it records, so the script writes its
# result to a file.
export KUBECTL ALIAS_RESULT=/tmp/e2e/talosctl-alias.result
rm -f "${ALIAS_RESULT}"
asciinema rec --quiet --overwrite --cols 120 --rows 36 \
  --command "hack/heimdall/e2e-talosctl-alias.sh ${CONTROLPLANE} ${WORKER}" /tmp/e2e/talosctl-alias.cast
[[ "$(cat "${ALIAS_RESULT}" 2>/dev/null || true)" == PASS ]] || fail "the thin talosctl check failed; see the recording talosctl-alias.cast"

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
  CP_IP="$(node_ip "${CONTROLPLANE}")"
  audit="$("${TALOSCTL}" -n "${CP_IP}" read /var/log/audit/kube/kube-apiserver.log | grep "\"resource\":\"resets\"" | grep "${READER}" | tail -1 || true)"
  [[ -n "${audit}" ]] || fail "the audit log of kube-apiserver has no entry for the refused reset"
  echo "\$ talosctl read /var/log/audit/kube/kube-apiserver.log | grep resets | tail -1" >> "${TRANSCRIPT}"
  echo "${audit}" >> "${TRANSCRIPT}"
fi

kubectl delete clusterrolebinding e2e-node-reader >/dev/null
kubectl delete serviceaccount -n default node-reader >/dev/null

# A Kubernetes upgrade through the API, before the upgrades of the operating system, so that it
# runs on the version under test. asciinema does not return the exit code of the command it
# records, so the script writes its result to a file.
export KUBECTL NODEAPI_K8S_UPGRADE_RESULT=/tmp/e2e/kubernetes-upgrade.result
rm -f "${NODEAPI_K8S_UPGRADE_RESULT}"
asciinema rec --quiet --overwrite --cols 120 --rows 36 \
  --command "hack/heimdall/e2e-nodeapi-kubernetes-upgrade.sh" /tmp/e2e/kubernetes-upgrade.cast
result="$(cat "${NODEAPI_K8S_UPGRADE_RESULT}" 2>/dev/null || true)"
[[ "${result}" == PASS ]] || fail "the Kubernetes upgrade through the API failed: ${result:-no result was written}; see the recording kubernetes-upgrade.cast"

# Upgrades through the API, last, because they reboot both nodes into another version.
if [[ -n "${NODEAPI_UPGRADE_IMAGE:-}" ]]; then
  cast="${NODEAPI_UPGRADE_CAST:-/tmp/e2e/nodeapi-upgrade.cast}"
  export NODEAPI_UPGRADE_RESULT="${NODEAPI_UPGRADE_RESULT:-/tmp/e2e/nodeapi-upgrade.result}"
  export KUBECTL

  if [[ -n "${TALOSCTL:-}" ]]; then
    trap 'kill $(jobs -p) 2>/dev/null || true' EXIT
    for node in "${CONTROLPLANE}" "${WORKER}"; do
      watch_memory "$(node_ip "${node}")" "${WORK}/memory-${node}" &
    done
  fi

  asciinema rec --quiet --overwrite --cols 120 --rows 36 \
    --command "hack/heimdall/e2e-nodeapi-upgrade.sh" "${cast}"

  result="$(cat "${NODEAPI_UPGRADE_RESULT}" 2>/dev/null || true)"
  [[ "${result}" == PASS ]] || fail "the upgrade through the API failed: ${result:-no result was written}"

  if [[ -n "${TALOSCTL:-}" ]]; then
    for node in "${CONTROLPLANE}" "${WORKER}"; do
      peak="$(sort -n "${WORK}/memory-${node}" | tail -1)"
      [[ -n "${peak}" ]] || fail "the memory use of nodeapi on ${node} could not be read during the upgrade"
      echo "nodeapi on ${node}: peak memory during the upgrade ${peak} bytes" | tee -a "${TRANSCRIPT}"
      check_memory "${node}" "$(node_ip "${node}")"
    done
  fi
fi

rm -rf "${WORK}"

echo "e2e-nodeapi: PASS"
