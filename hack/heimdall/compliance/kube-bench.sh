#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Runs the CIS Kubernetes Benchmark with kube-bench on one control plane node
# and one worker, as Jobs in the cluster, and saves the JSON results.
#
# kube-bench has no benchmark for Kubernetes 1.36 and later, so the newest
# CIS benchmark it ships is selected explicitly. The checks look for files
# where kubeadm puts them; HeimdallOS keeps several of them elsewhere, and
# such checks are reported as failed or as warnings, not left out.
#
# Usage: hack/heimdall/compliance/kube-bench.sh <results-dir>

set -euo pipefail

RESULTS_DIR="${1:?usage: $0 <results-dir>}"
KUBE_BENCH_IMAGE="docker.io/aquasec/kube-bench:v0.17.0@sha256:6ec44f70a156bc2b622a421c6848b280bfd514fd28ae198d8e78ea1c943984ea"
BENCHMARK="${KUBE_BENCH_BENCHMARK:-cis-2.0}"
NAMESPACE="compliance-kube-bench"
MARKER="=== kube-bench json ==="

mkdir -p "${RESULTS_DIR}"
cp tests/compliance/cis-exceptions.yaml "${RESULTS_DIR}/cis-exceptions.yaml"
echo "${BENCHMARK}" > "${RESULTS_DIR}/benchmark"

# kube-bench reads host files and processes, which the baseline Pod Security
# level that HeimdallOS enforces by default does not allow.
kubectl create namespace "${NAMESPACE}" --dry-run=client -o yaml | kubectl apply -f -
kubectl label namespace "${NAMESPACE}" --overwrite pod-security.kubernetes.io/enforce=privileged

controlplane="$(kubectl get nodes -l node-role.kubernetes.io/control-plane -o jsonpath='{.items[0].metadata.name}')"
worker="$(kubectl get nodes -l '!node-role.kubernetes.io/control-plane' -o jsonpath='{.items[0].metadata.name}')"

run_on() {
  local name="$1" node="$2" targets="$3"

  kubectl -n "${NAMESPACE}" delete job "${name}" --ignore-not-found --wait
  kubectl -n "${NAMESPACE}" apply -f - <<JOB
apiVersion: batch/v1
kind: Job
metadata:
  name: ${name}
spec:
  backoffLimit: 0
  template:
    spec:
      hostPID: true
      nodeName: ${node}
      restartPolicy: Never
      tolerations:
        - operator: Exists
      containers:
        - name: kube-bench
          image: ${KUBE_BENCH_IMAGE}
          command:
            - sh
            - -c
            - kube-bench run --benchmark ${BENCHMARK} --targets ${targets} --json --outputfile /tmp/results.json; echo "${MARKER}"; cat /tmp/results.json
          volumeMounts:
            - {name: etc-kubernetes, mountPath: /etc/kubernetes, readOnly: true}
            - {name: var-lib-kubelet, mountPath: /var/lib/kubelet, readOnly: true}
            - {name: var-lib-etcd, mountPath: /var/lib/etcd, readOnly: true}
            - {name: etc-cni, mountPath: /etc/cni/net.d, readOnly: true}
      volumes:
        - {name: etc-kubernetes, hostPath: {path: /etc/kubernetes}}
        - {name: var-lib-kubelet, hostPath: {path: /var/lib/kubelet}}
        - {name: var-lib-etcd, hostPath: {path: /var/lib/etcd}}
        - {name: etc-cni, hostPath: {path: /etc/cni/net.d}}
JOB

  if ! kubectl -n "${NAMESPACE}" wait --for=condition=complete --timeout=10m "job/${name}"; then
    echo "kube-bench: job ${name} on ${node} did not complete" >&2
    kubectl -n "${NAMESPACE}" describe job "${name}" >&2 || true
  fi

  kubectl -n "${NAMESPACE}" logs "job/${name}" > "${RESULTS_DIR}/${name}.log"
  sed -n "/^${MARKER}\$/,\$p" "${RESULTS_DIR}/${name}.log" | tail -n +2 > "${RESULTS_DIR}/${name}.json"
  echo "{\"node\": \"${node}\", \"targets\": \"${targets}\"}" > "${RESULTS_DIR}/${name}.meta.json"
}

run_on controlplane "${controlplane}" master,controlplane,etcd,policies,node
run_on worker "${worker}" node

kubectl delete namespace "${NAMESPACE}" --wait=false
