#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Upgrades Kubernetes on the test cluster with nothing but kubectl: a
# KubernetesUpgrade of node.heimdallos.dev, first as a server-side dry run,
# then for real, while a second upgrade is refused. At the end every node runs
# the kubelet of the new version and kube-apiserver reports it.
# e2e-nodeapi.sh runs it under asciinema, so the recording shows the commands
# and their real output.
#
# NODEAPI_K8S_UPGRADE_TO names the version to upgrade to. By default it is the
# next patch release of the version the cluster runs, if registry.k8s.io and
# ghcr.io/siderolabs/kubelet have its images, and otherwise the version the
# cluster runs: an upgrade to the same version still runs every step, from the
# checks to the manifest sync, and only the version check at the end cannot
# show a change. NODEAPI_K8S_UPGRADE_TIMEOUT is how many seconds the upgrade may
# take, 2400 by default. The script writes PASS or the reason it failed to
# NODEAPI_K8S_UPGRADE_RESULT, because asciinema does not pass on the exit code
# of the command it records.

set -euo pipefail

KUBECTL="${KUBECTL:-kubectl}"
RESULT="${NODEAPI_K8S_UPGRADE_RESULT:-/tmp/e2e/kubernetes-upgrade.result}"
TIMEOUT="${NODEAPI_K8S_UPGRADE_TIMEOUT:-2400}"
GROUP="node.heimdallos.dev"
WORK="$(mktemp -d)"

mkdir -p "$(dirname "${RESULT}")"
: > "${RESULT}"

fail() {
  echo "e2e-nodeapi-kubernetes-upgrade: FAIL: $*" | tee "${RESULT}" >&2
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

# capture is show for a command whose output the script checks: the output is printed and
# left in LAST, and a failure of the command fails the script.
capture() {
  printf '\n$ %s\n' "$1"
  LAST="$(eval "$1" 2>&1)" || { echo "${LAST}"; fail "command failed: $1"; }
  echo "${LAST}"
}

# server_version prints the version kube-apiserver reports, without the leading v.
server_version() {
  kubectl version -o json 2>/dev/null | jq -r '.serverVersion.gitVersion // empty' | sed 's/^v//'
}

# image_exists reports whether the registry has the image; without crane nothing is known.
image_exists() {
  command -v crane >/dev/null && timeout 60 crane digest "$1" >/dev/null 2>&1
}

# phase_of prints the phase of the upgrade, or nothing while kube-apiserver restarts.
phase_of() {
  kubectl get kubernetesupgrade "$1" -o jsonpath='{.status.phase}' 2>/dev/null || true
}

cd "${WORK}"

CURRENT="$(server_version)"
[[ -n "${CURRENT}" ]] || fail "kube-apiserver does not report its version"

TARGET="${NODEAPI_K8S_UPGRADE_TO:-}"
if [[ -z "${TARGET}" ]]; then
  IFS=. read -r major minor patch <<<"${CURRENT%%[-+]*}"
  next="${major}.${minor}.$((patch + 1))"
  if image_exists "registry.k8s.io/kube-apiserver:v${next}" && image_exists "ghcr.io/siderolabs/kubelet:v${next}"; then
    TARGET="${next}"
  else
    TARGET="${CURRENT}"
    printf '\n# Kubernetes %s has no images yet, so the cluster is upgraded to the version it runs, %s\n' "${next}" "${CURRENT}"
  fi
fi

cat > kubernetes-upgrade.yaml <<EOF
apiVersion: ${GROUP}/v1alpha1
kind: KubernetesUpgrade
metadata:
  generateName: kubernetes-upgrade-
spec:
  toVersion: ${TARGET}
EOF

show "kubectl get nodes"
show "cat kubernetes-upgrade.yaml"

# A server-side dry run checks the cluster and changes nothing.
capture "kubectl create -f kubernetes-upgrade.yaml --dry-run=server -o jsonpath='{.status.phase}: {.status.message}{\"\\n\"}'"
[[ "${LAST}" == DryRun:* ]] || fail "the dry run did not return the DryRun phase"
[[ -z "$(kubectl get kubernetesupgrades -o name)" ]] || fail "the dry run left a KubernetesUpgrade behind"

# The real upgrade runs in the background on the control plane node that received it.
capture "kubectl create -f kubernetes-upgrade.yaml -o jsonpath='{.metadata.name} {.status.phase}: {.status.message}{\"\\n\"}'"
NAME="${LAST%% *}"
[[ "${LAST}" == "${NAME} Accepted:"* ]] || fail "the KubernetesUpgrade was not accepted"

# Only one upgrade runs at a time: a second one is refused with the name of the first.
printf '\n$ kubectl create -f kubernetes-upgrade.yaml\n'
if second="$(kubectl create -f kubernetes-upgrade.yaml 2>&1)"; then
  echo "${second}"
  fail "a second KubernetesUpgrade was accepted while ${NAME} runs"
fi
echo "${second}"
[[ "${second}" == *"Kubernetes upgrade ${NAME} is running"* ]] || fail "the refusal of the second upgrade does not name ${NAME}"

printf '\n# waiting up to %s seconds for %s to finish\n' "${TIMEOUT}" "${NAME}"
deadline=$((SECONDS + TIMEOUT))
shown=0
phase=""
while ((SECONDS < deadline)); do
  phase="$(phase_of "${NAME}")"
  [[ "${phase}" == Succeeded || "${phase}" == Failed ]] && break
  if ((SECONDS >= shown)); then
    show "kubectl get kubernetesupgrades" || true
    shown=$((SECONDS + 60))
  fi
  sleep 10
done

show "kubectl get kubernetesupgrades -o wide" || true
show "kubectl get --raw '/apis/${GROUP}/v1alpha1/kubernetesupgrades/${NAME}/log?tailLines=25'" || true

case "${phase}" in
  Succeeded) ;;
  Failed) fail "the upgrade failed: $(kubectl get kubernetesupgrade "${NAME}" -o jsonpath='{.status.message}')" ;;
  *) fail "the upgrade did not finish within ${TIMEOUT} seconds; its phase is ${phase:-unknown}" ;;
esac

show "kubectl get kubernetesupgrade ${NAME} -o yaml"

# Every node runs the kubelet of the new version, and so does kube-apiserver.
for node in $(kubectl get nodes -o jsonpath='{.items[*].metadata.name}'); do
  kubectl wait --for=condition=Ready "node/${node}" --timeout=300s >/dev/null || fail "node ${node} is not ready after the upgrade"
done
show "kubectl get nodes"

for _ in $(seq 1 30); do
  versions="$(kubectl get nodes -o jsonpath='{range .items[*]}{.status.nodeInfo.kubeletVersion}{"\n"}{end}' | sort -u)"
  [[ "${versions}" == "v${TARGET}" ]] && break
  sleep 10
done
[[ "${versions}" == "v${TARGET}" ]] || fail "the kubelets run ${versions//$'\n'/, }, not v${TARGET}"

capture "kubectl version -o json | jq -r .serverVersion.gitVersion"
[[ "${LAST}" == "v${TARGET}" ]] || fail "kube-apiserver reports ${LAST}, not v${TARGET}"

cd /
rm -rf "${WORK}"
echo PASS > "${RESULT}"
printf '\ne2e-nodeapi-kubernetes-upgrade: PASS\n'
