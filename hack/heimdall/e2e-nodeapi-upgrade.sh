#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Upgrades a worker and then the control plane node of the test cluster with
# nothing but kubectl: an Upgrade object of node.heimdallos.dev per node, and
# kubectl get nodeinfos to see the new version. e2e-nodeapi.sh runs it under
# asciinema, so the recording shows the commands and their real output.
#
# NODEAPI_UPGRADE_IMAGE names the installer image to upgrade to, and
# NODEAPI_UPGRADE_VERSION the version that image installs. The script writes
# PASS or the reason it failed to NODEAPI_UPGRADE_RESULT, because asciinema
# does not pass on the exit code of the command it records.

set -euo pipefail

KUBECTL="${KUBECTL:-kubectl}"
IMAGE="${NODEAPI_UPGRADE_IMAGE:?NODEAPI_UPGRADE_IMAGE must name the installer image to upgrade to}"
VERSION="${NODEAPI_UPGRADE_VERSION:?NODEAPI_UPGRADE_VERSION must name the version the image installs}"
RESULT="${NODEAPI_UPGRADE_RESULT:-/tmp/e2e/nodeapi-upgrade.result}"
GROUP="node.heimdallos.dev"
WORK="$(mktemp -d)"

: > "${RESULT}"

fail() {
  echo "e2e-nodeapi-upgrade: FAIL: $*" | tee "${RESULT}" >&2
  exit 1
}

kubectl() {
  "${KUBECTL}" "$@"
}

# show prints a command as a prompt line, then runs it. The command is printed as it is
# written, with its quotes, so that a reader can copy it.
show() {
  printf '\n$ %s\n' "$1"
  eval "$1"
}

# ready_of prints whether the node reports itself ready through the node API.
ready_of() {
  kubectl get nodeinfo "$1" -o jsonpath='{.status.ready}' 2>/dev/null || true
}

# version_of prints the version a node reports through the node API, or nothing while the API
# does not answer, as during the reboot of the control plane node.
version_of() {
  kubectl get nodeinfo "$1" -o jsonpath='{.status.version}' 2>/dev/null || true
}

# upgrade creates an Upgrade for the node, saved under a file name with the role of the node,
# and waits until the node reports the new version, Kubernetes reports it ready and the node
# is schedulable again. For the
# worker it first shows what a server-side dry run returns.
upgrade() {
  local node="$1" file="upgrade-$2.yaml" current=""

  cat > "${file}" <<EOF
apiVersion: ${GROUP}/v1alpha1
kind: Upgrade
metadata:
  generateName: upgrade-
spec:
  nodeName: ${node}
  image: ${IMAGE}
EOF

  show "cat ${file}"

  if [[ "$2" == worker ]]; then
    show "kubectl create -f ${file} --dry-run=server -o yaml" || fail "the dry run of the Upgrade of ${node} was refused"
  fi

  show "kubectl create -f ${file} -o jsonpath='{.metadata.name} {.status.phase}: {.status.message}{\"\\n\"}'" ||
    fail "the Upgrade of ${node} was not accepted"

  printf '\n# waiting for %s to report %s\n' "${node}" "${VERSION}"

  for _ in $(seq 1 240); do
    current="$(version_of "${node}")"
    [[ "${current}" == "${VERSION}" ]] && break
    sleep 5
  done

  [[ "${current}" == "${VERSION}" ]] || fail "node ${node} reports version ${current:-nothing}, not ${VERSION}"

  kubectl wait --for=condition=Ready "node/${node}" --timeout=600s >/dev/null ||
    fail "node ${node} is not ready after the upgrade"

  for _ in $(seq 1 60); do
    [[ "$(ready_of "${node}")" == true ]] && break
    sleep 5
  done

  [[ "$(ready_of "${node}")" == true ]] || fail "node ${node} does not report itself ready after the upgrade"

  # the node cordoned itself for the drain and takes the cordon back once it is up again
  for _ in $(seq 1 60); do
    [[ "$(kubectl get node "${node}" -o jsonpath='{.spec.unschedulable}')" != true ]] && return
    sleep 5
  done

  fail "node ${node} is still cordoned after the upgrade"
}

cd "${WORK}"

CONTROLPLANE="$(kubectl get nodes -l node-role.kubernetes.io/control-plane -o jsonpath='{.items[0].metadata.name}')"
WORKER="$(kubectl get nodes -l '!node-role.kubernetes.io/control-plane' -o jsonpath='{.items[0].metadata.name}')"

show "kubectl get nodeinfos"

for node in "${WORKER}" "${CONTROLPLANE}"; do
  [[ "$(version_of "${node}")" != "${VERSION}" ]] || fail "node ${node} already runs ${VERSION}, so an upgrade would show nothing"
done

upgrade "${WORKER}" worker
show "kubectl get nodeinfos"

upgrade "${CONTROLPLANE}" controlplane

# the API service comes back with kube-apiserver on the upgraded control plane node
kubectl wait --for=condition=Available "apiservice/v1alpha1.${GROUP}" --timeout=600s >/dev/null
show "kubectl get nodeinfos"
show "kubectl get nodes"

for node in "${WORKER}" "${CONTROLPLANE}"; do
  [[ "$(version_of "${node}")" == "${VERSION}" ]] || fail "node ${node} does not report ${VERSION} at the end"
done

cd /
rm -rf "${WORK}"
echo PASS > "${RESULT}"
printf '\ne2e-nodeapi-upgrade: PASS\n'
