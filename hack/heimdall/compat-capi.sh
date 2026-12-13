#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
set -euo pipefail

: "${TALOSCTL:?Set the HeimdallOS client binary}"
: "${COMPAT_RELEASE_DIR:?Set the verified release tools directory}"
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
work="$(mktemp -d "${TMPDIR:-/tmp}/heimdall-compat-capi.XXXXXX")"
kind_name="compat-capi-${GITHUB_RUN_ID:-$$}"
kind_created=false
kind_image=kindest/node:v1.36.4@sha256:099e049362a1526b2db71494e1947aae99bd16290d7c895f2b7ea312e3cbfaed
image_created=false
cleanup() {
  local result=$?
  trap - EXIT
  if [[ "${kind_created}" == true ]]; then
    "${COMPAT_RELEASE_DIR}/capi/kind" delete cluster --name "${kind_name}" || result=1
  fi
  if [[ "${image_created}" == true ]] && docker image inspect "${kind_image}" >/dev/null 2>&1; then
    docker image rm "${kind_image}" || result=1
  fi
  rm -rf "${work}"
  exit "${result}"
}
trap cleanup EXIT
umask 077
export PATH="${COMPAT_RELEASE_DIR}/capi:${PATH}"
export XDG_CACHE_HOME="${work}/cache"
export COMPAT_NODE_IP="${COMPAT_NODE_IP:-172.28.70.2}"
export COMPAT_INSTALLER="ghcr.io/heimdallos/installer:${COMPAT_OS_VERSION:-v1.15.0-heimdall.1}"
export KUBECONFIG="${COMPAT_MANAGEMENT_KUBECONFIG:-${work}/kubeconfig}"
if [[ -z "${COMPAT_MANAGEMENT_KUBECONFIG:-}" ]]; then
  if ! docker image inspect "${kind_image}" >/dev/null 2>&1; then
    image_created=true
  fi
  kind_created=true
  kind create cluster --name "${kind_name}" --kubeconfig "${KUBECONFIG}" --wait 5m \
    --image "${kind_image}"
fi
printf 'COMPAT_START ecosystem capi-generation\n'
clusterctl init --core cluster-api:v1.10.10 --bootstrap talos:v0.6.13 --control-plane talos:v0.5.14
for namespace in capi-system cabpt-system cacppt-system; do
  kubectl -n "${namespace}" wait --for=condition=Available deployment --all --timeout=300s
done

# Configuration-generation fallback: QEMU supplies the node outside CAPI.
# These minimal infrastructure objects let the released control-plane provider
# create a Machine and TalosConfig. No infrastructure lifecycle is claimed.
python3 - "${work}/infrastructure.json" <<'PY'
import json
import sys

group = "infrastructure.cluster.x-k8s.io"
items = []
for kind in ("CompatCluster", "CompatMachine", "CompatMachineTemplate"):
    plural = kind.lower() + "s"
    schema = {"type": "object", "properties": {
        key: {"type": "object", "x-kubernetes-preserve-unknown-fields": True}
        for key in ("spec", "status")}}
    items.append({"apiVersion": "apiextensions.k8s.io/v1", "kind": "CustomResourceDefinition",
                  "metadata": {"name": plural + "." + group,
                               "labels": {"cluster.x-k8s.io/v1beta1": "v1alpha1"}},
                  "spec": {"group": group, "scope": "Namespaced",
                           "names": {"kind": kind, "plural": plural, "singular": kind.lower()},
                           "versions": [{"name": "v1alpha1", "served": True, "storage": True,
                                         "schema": {"openAPIV3Schema": schema},
                                         "subresources": {"status": {}}}]}})
with open(sys.argv[1], "w", encoding="utf-8") as stream:
    json.dump({"apiVersion": "v1", "kind": "List", "items": items}, stream)
PY
kubectl apply -f "${work}/infrastructure.json"
kubectl wait --for=condition=Established --timeout=60s -f "${work}/infrastructure.json"
sed -e "s|COMPAT_NODE_IP|${COMPAT_NODE_IP}|g" -e "s|COMPAT_INSTALLER|${COMPAT_INSTALLER}|g" \
  "${root}/tests/compat/ecosystem/capi.yaml" > "${work}/resources.yaml"
kubectl apply -f "${work}/resources.yaml"
kubectl -n compat-capi patch compatclusters compat --subresource=status --type=merge -p '{"status":{"ready":true}}'
secret=""
for ((attempt=0; attempt<120; attempt++)); do
  secret="$(kubectl -n compat-capi get talosconfigs -o 'jsonpath={.items[0].status.dataSecretName}' 2>/dev/null || true)"
  [[ -n "${secret}" ]] && break
  sleep 5
done
if [[ -z "${secret}" ]]; then
  kubectl -n compat-capi get clusters,taloscontrolplanes,machines,talosconfigs
  echo 'CAPI did not generate a bootstrap payload' >&2
  exit 1
fi
kubectl -n compat-capi get secret "${secret}" -o 'jsonpath={.data.value}' | base64 -d > "${work}/machine.yaml"
kubectl -n compat-capi get clusters,taloscontrolplanes,machines,talosconfigs
"${TALOSCTL}" validate --config "${work}/machine.yaml" --mode metal
printf 'COMPAT_PASS ecosystem capi-generation\n'
printf 'COMPAT_START ecosystem capi-apply\n'
if [[ "${COMPAT_EXTERNAL_NODE:-false}" == true ]]; then
  timeout 30 "${TALOSCTL}" --nodes "${COMPAT_NODE_IP}" apply-config --insecure --file "${work}/machine.yaml"
else
  export COMPAT_ASSETS="${COMPAT_RELEASE_DIR}/heimdall"
  unset COMPAT_NODE_ACTION
  "${root}/hack/heimdall/compat-accept.sh" "${work}/machine.yaml" ecosystem-capi
fi
printf 'COMPAT_PASS ecosystem capi-apply\n'
