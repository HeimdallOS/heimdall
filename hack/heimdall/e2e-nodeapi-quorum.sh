#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Checks the etcd quorum rules of the node.heimdallos.dev API on a running cluster with three
# healthy control plane nodes: a reset and an upgrade of one of them are allowed, because etcd
# keeps quorum without it. For that, nodeapi must reach the other etcd members; when it cannot,
# they count as down and it refuses both. Everything is a server-side dry run, so the cluster
# does not change.
#
# hack/test/e2e-discovery.sh runs it, because that suite boots three control plane nodes. It
# needs KUBECONFIG and KUBECTL.

set -euo pipefail

KUBECTL="${KUBECTL:-kubectl}"
GROUP="node.heimdallos.dev"
WORK="$(mktemp -d)"
trap 'rm -rf "${WORK}"' EXIT

fail() {
  echo "e2e-nodeapi-quorum: FAIL: $*" >&2
  exit 1
}

# dry_run creates the object in a file as a server-side dry run and prints the fields of its
# status that the JSONPath template names.
dry_run() {
  "${KUBECTL}" create -f "$1" --dry-run=server -o jsonpath="$2" 2>&1 || true
}

for _ in $(seq 1 60); do
  "${KUBECTL}" get apiservice "v1alpha1.${GROUP}" >/dev/null 2>&1 && break
  sleep 5
done
"${KUBECTL}" wait --for=condition=Available "apiservice/v1alpha1.${GROUP}" --timeout=300s >/dev/null

mapfile -t controlplanes < <("${KUBECTL}" get nodes -l node-role.kubernetes.io/control-plane -o name | cut -d/ -f2)
[[ "${#controlplanes[@]}" -eq 3 ]] || fail "the cluster has ${#controlplanes[@]} control plane nodes, the check needs 3"

for node in "${controlplanes[@]}"; do
  cat > "${WORK}/reset.yaml" <<YAML
apiVersion: ${GROUP}/v1alpha1
kind: Reset
metadata:
  name: reset-${node}
spec:
  nodeName: ${node}
  confirmNodeName: ${node}
YAML
  cat > "${WORK}/upgrade.yaml" <<YAML
apiVersion: ${GROUP}/v1alpha1
kind: Upgrade
metadata:
  name: upgrade-${node}
spec:
  nodeName: ${node}
  image: ghcr.io/heimdallos/installer:latest
YAML

  answer="$(dry_run "${WORK}/reset.yaml" '{.status.phase}, etcd keeps {.status.etcd.remaining} of {.status.etcd.members} members and needs {.status.etcd.quorum}')"
  echo "reset of ${node}: ${answer}"
  [[ "${answer}" == "DryRun, etcd keeps 2 of 3 members and needs 2" ]] || fail "the reset of one control plane node of three is not allowed"

  answer="$(dry_run "${WORK}/upgrade.yaml" '{.status.phase}')"
  echo "upgrade of ${node}: ${answer}"
  [[ "${answer}" == "DryRun" ]] || fail "the upgrade of one control plane node of three is not allowed"
done

echo "e2e-nodeapi-quorum: PASS"
