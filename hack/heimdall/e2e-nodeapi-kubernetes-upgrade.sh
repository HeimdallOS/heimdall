#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Upgrades Kubernetes on the test cluster with nothing but kubectl: a
# KubernetesUpgrade of node.heimdallos.dev, first as a server-side dry run, then
# one that is canceled with kubectl delete, then one that runs to the end while a
# second upgrade is refused. Then the thin talosctl runs upgrade-k8s, which waits
# until the upgrade ends, as talosctl did. After each upgrade every node runs the
# kubelet of the new version, kube-apiserver reports it, and the log of the
# upgrade and the kube-apiserver pod show that kube-apiserver was restarted.
# e2e-nodeapi.sh runs it under asciinema, so the recording shows the commands and
# their real output.
#
# The upgrade has to change the version, or it proves little. The cluster boots
# with the Kubernetes version of the release, and the version to upgrade to is
# chosen in this order:
#
#   - NODEAPI_K8S_UPGRADE_TO, when it is set, for both upgrades; it may be the
#     version the cluster runs, and then the version checks show no change;
#   - the next patch release, when registry.k8s.io and ghcr.io/siderolabs/kubelet
#     have its images; both upgrades go to it;
#   - otherwise the newest release candidate of the version the cluster runs: the
#     first upgrade moves the cluster to it, within the same minor version, which
#     is a downgrade and sets spec.allowDowngrade, and the thin talosctl moves it
#     back, so the cluster ends where it began.
#
# NODEAPI_K8S_UPGRADE_ALLOW_DOWNGRADE=true sets spec.allowDowngrade for an
# explicit NODEAPI_K8S_UPGRADE_TO below the version the cluster runs.
#
# Without any of them the script fails rather than upgrade to the version the
# cluster runs. NODEAPI_K8S_UPGRADE_TIMEOUT is how many seconds one upgrade may
# take, 2400 by default. ALIAS names the thin talosctl,
# _out/talosctl-alias-linux-amd64 by default. The script writes PASS or the
# reason it failed to NODEAPI_K8S_UPGRADE_RESULT, because asciinema does not pass
# on the exit code of the command it records.

set -euo pipefail

KUBECTL="${KUBECTL:-kubectl}"
ALIAS="${ALIAS:-${PWD}/_out/talosctl-alias-linux-amd64}"
RESULT="${NODEAPI_K8S_UPGRADE_RESULT:-/tmp/e2e/kubernetes-upgrade.result}"
TIMEOUT="${NODEAPI_K8S_UPGRADE_TIMEOUT:-2400}"
GROUP="node.heimdallos.dev"
LEASE="heimdallos-kubernetes-upgrade"
WORK="$(mktemp -d)"

mkdir -p "$(dirname "${RESULT}")"
: > "${RESULT}"

fail() {
  echo "e2e-nodeapi-kubernetes-upgrade: FAIL: $*" | tee "${RESULT}" >&2
  exit 1
}

[[ -x "${ALIAS}" ]] || fail "${ALIAS} is missing; build it with make talosctl-alias-linux-amd64"

# The thin talosctl runs kubectl from PATH.
if [[ "${KUBECTL}" == */* ]]; then
  PATH="$(dirname "$(realpath "${KUBECTL}")"):${PATH}"
fi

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

# images_exist reports whether the registries have every image of a Kubernetes version.
images_exist() {
  command -v crane >/dev/null || return 1
  local image
  for image in registry.k8s.io/kube-apiserver registry.k8s.io/kube-controller-manager \
    registry.k8s.io/kube-scheduler registry.k8s.io/kube-proxy ghcr.io/siderolabs/kubelet; do
    timeout 60 crane digest "${image}:v$1" >/dev/null 2>&1 || return 1
  done
}

# newest_candidate prints the newest release candidate of a version that has every image.
newest_candidate() {
  command -v crane >/dev/null || return 0
  local candidate
  for candidate in $(timeout 60 crane ls registry.k8s.io/kube-apiserver 2>/dev/null | grep -E "^v$1-rc\.[0-9]+$" | sort -rV); do
    if images_exist "${candidate#v}"; then
      echo "${candidate#v}"
      return 0
    fi
  done
}

# phase_of prints the phase of the upgrade, or nothing while kube-apiserver restarts.
phase_of() {
  kubectl get kubernetesupgrade "$1" -o jsonpath='{.status.phase}' 2>/dev/null || true
}

# apiserver_pods prints the UIDs of the kube-apiserver pods, which change when kube-apiserver
# restarts with a new static pod.
apiserver_pods() {
  kubectl get pods -n kube-system -l k8s-app=kube-apiserver -o jsonpath='{.items[*].metadata.uid}' 2>/dev/null || true
}

# wait_for_lock waits until no upgrade holds the lock.
wait_for_lock() {
  local holder
  for _ in $(seq 1 60); do
    holder="$(kubectl get lease -n kube-system "${LEASE}" -o jsonpath='{.spec.holderIdentity}' 2>/dev/null || echo unknown)"
    [[ -z "${holder}" ]] && return 0
    sleep 5
  done
  fail "Kubernetes upgrade ${holder} still holds the lock"
}

# wait_for_end waits until the upgrade NAME ends and leaves its phase in PHASE.
wait_for_end() {
  local name="$1" deadline=$((SECONDS + TIMEOUT)) shown=0
  printf '\n# waiting up to %s seconds for %s to finish\n' "${TIMEOUT}" "${name}"
  PHASE=""
  while ((SECONDS < deadline)); do
    PHASE="$(phase_of "${name}")"
    [[ "${PHASE}" == Succeeded || "${PHASE}" == Failed ]] && return 0
    if ((SECONDS >= shown)); then
      show "kubectl get kubernetesupgrades" || true
      shown=$((SECONDS + 60))
    fi
    sleep 10
  done
}

# check_version waits until every node runs the kubelet of VERSION, and checks that
# kube-apiserver reports it.
check_version() {
  local version="$1" node versions=""
  for node in $(kubectl get nodes -o jsonpath='{.items[*].metadata.name}'); do
    kubectl wait --for=condition=Ready "node/${node}" --timeout=300s >/dev/null || fail "node ${node} is not ready after the upgrade"
  done
  show "kubectl get nodes"

  for _ in $(seq 1 30); do
    versions="$(kubectl get nodes -o jsonpath='{range .items[*]}{.status.nodeInfo.kubeletVersion}{"\n"}{end}' | sort -u)"
    [[ "${versions}" == "v${version}" ]] && break
    sleep 10
  done
  [[ "${versions}" == "v${version}" ]] || fail "the kubelets run ${versions//$'\n'/, }, not v${version}"

  capture "kubectl version -o json | jq -r .serverVersion.gitVersion"
  [[ "${LAST}" == "v${version}" ]] || fail "kube-apiserver reports ${LAST}, not v${version}"
}

# check_no_diffs checks that neither the record of an upgrade nor its log subresource keeps a
# diff of a manifest or the data of a Secret: readers of the node API can read both.
check_no_diffs() {
  local name="$1" record log marker
  record="$(kubectl get configmap -n kube-system "heimdallos-kubernetes-upgrade-${name}" -o jsonpath='{.data.log}')" ||
    fail "the record of ${name} cannot be read"
  log="$(kubectl get --raw "/apis/${GROUP}/v1alpha1/kubernetesupgrades/${name}/log")" || fail "the log of ${name} cannot be read"
  for marker in '--- a/' '+++ b/' '@@ -' 'stringData:' 'token-secret:' 'token-id:'; do
    [[ "${record}" != *"${marker}"* ]] || fail "the record of ${name} keeps a diff or Secret data: it contains ${marker}"
    [[ "${log}" != *"${marker}"* ]] || fail "the log of ${name} keeps a diff or Secret data: it contains ${marker}"
  done
  printf '\n# the record and the log of %s keep no diff and no Secret data\n' "${name}"
}

# check_restart checks that an upgrade to a new version restarted kube-apiserver: its log says
# so, and the kube-apiserver pod is a new one.
check_restart() {
  local name="$1" version="$2" pods_before="$3"
  capture "kubectl get --raw '/apis/${GROUP}/v1alpha1/kubernetesupgrades/${name}/log' | grep -E 'kube-apiserver|successfully updated'"
  [[ "${LAST}" == *"updating \"kube-apiserver\" to version \"${version}\""* ]] || fail "the log of ${name} does not show the update of kube-apiserver to ${version}"
  [[ "${LAST}" == *"waiting for kube-apiserver pod update"* ]] || fail "the log of ${name} does not show that kube-apiserver was restarted"
  [[ "${LAST}" == *"successfully updated"* ]] || fail "the log of ${name} does not show a successful update of kube-apiserver"

  local pods_after=""
  for _ in $(seq 1 30); do
    pods_after="$(apiserver_pods)"
    [[ -n "${pods_after}" && "${pods_after}" != "${pods_before}" ]] && break
    sleep 5
  done
  [[ -n "${pods_after}" && "${pods_after}" != "${pods_before}" ]] || fail "the kube-apiserver pod is the same as before ${name}, so kube-apiserver was not restarted"
  printf '\n# the kube-apiserver pod is a new one: %s, before %s\n' "${pods_after}" "${pods_before}"
}

cd "${WORK}"

CURRENT="$(server_version)"
[[ -n "${CURRENT}" ]] || fail "kube-apiserver does not report its version"

ALLOW_DOWNGRADE="${NODEAPI_K8S_UPGRADE_ALLOW_DOWNGRADE:-false}"

if [[ -n "${NODEAPI_K8S_UPGRADE_TO:-}" ]]; then
  FIRST="${NODEAPI_K8S_UPGRADE_TO}"
  FINAL="${FIRST}"
  [[ "${FIRST}" != "${CURRENT}" ]] || printf '\n# NODEAPI_K8S_UPGRADE_TO is the version the cluster runs, %s, so the versions do not change\n' "${CURRENT}"
else
  IFS=. read -r major minor patch <<<"${CURRENT%%[-+]*}"
  next="${major}.${minor}.$((patch + 1))"
  if images_exist "${next}"; then
    FIRST="${next}"
    FINAL="${next}"
  else
    FIRST="$(newest_candidate "${CURRENT}")"
    FINAL="${CURRENT}"
    ALLOW_DOWNGRADE=true
    [[ -n "${FIRST}" ]] || fail "neither Kubernetes ${next} nor a release candidate of ${CURRENT} has every image, so no upgrade can change the version; set NODEAPI_K8S_UPGRADE_TO to a version with images"
    printf '\n# Kubernetes %s has no images yet: the cluster moves to the release candidate %s and back to %s\n' "${next}" "${FIRST}" "${CURRENT}"
  fi
fi

cat > kubernetes-upgrade.yaml <<EOF
apiVersion: ${GROUP}/v1alpha1
kind: KubernetesUpgrade
metadata:
  generateName: kubernetes-upgrade-
spec:
  toVersion: ${FIRST}
  allowDowngrade: ${ALLOW_DOWNGRADE}
EOF

show "kubectl get nodes"
show "cat kubernetes-upgrade.yaml"

# A server-side dry run checks the cluster and changes nothing.
capture "kubectl create -f kubernetes-upgrade.yaml --dry-run=server -o jsonpath='{.status.phase}: {.status.message}{\"\\n\"}'"
[[ "${LAST}" == DryRun:* ]] || fail "the dry run did not return the DryRun phase"
[[ -z "$(kubectl get kubernetesupgrades -o name)" ]] || fail "the dry run left a KubernetesUpgrade behind"

# An upgrade is canceled with kubectl delete: the run stops, the upgrade stays as Failed,
# and a second delete removes it.
capture "kubectl create -f kubernetes-upgrade.yaml -o jsonpath='{.metadata.name}{\"\\n\"}'"
CANCELED="${LAST}"
capture "kubectl delete kubernetesupgrade ${CANCELED}"
wait_for_end "${CANCELED}"
capture "kubectl get kubernetesupgrade ${CANCELED} -o jsonpath='{.status.phase}: {.status.message}{\"\\n\"}'"
[[ "${LAST}" == "Failed: "*"was canceled by "* ]] || fail "the deleted upgrade ${CANCELED} was not canceled"
wait_for_lock
capture "kubectl delete kubernetesupgrade ${CANCELED}"
if kubectl get kubernetesupgrade "${CANCELED}" >/dev/null 2>&1; then
  fail "the second delete did not remove ${CANCELED}"
fi

# The real upgrade runs in the background on the control plane node that received it.
PODS="$(apiserver_pods)"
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

wait_for_end "${NAME}"

show "kubectl get kubernetesupgrades -o wide" || true
show "kubectl get --raw '/apis/${GROUP}/v1alpha1/kubernetesupgrades/${NAME}/log?tailLines=25'" || true
show "kubectl get events -n kube-system --field-selector involvedObject.name=${NAME}" || true

case "${PHASE}" in
  Succeeded) ;;
  Failed) fail "the upgrade failed: $(kubectl get kubernetesupgrade "${NAME}" -o jsonpath='{.status.message}')" ;;
  *) fail "the upgrade did not finish within ${TIMEOUT} seconds; its phase is ${PHASE:-unknown}" ;;
esac

show "kubectl get kubernetesupgrade ${NAME} -o yaml"
check_no_diffs "${NAME}"
check_version "${FIRST}"
[[ "${FIRST}" == "${CURRENT}" ]] || check_restart "${NAME}" "${FIRST}" "${PODS}"

# The thin talosctl translates upgrade-k8s into a KubernetesUpgrade and waits until it ends,
# printing the log as it grows, as talosctl upgrade-k8s did.
wait_for_lock
PODS="$(apiserver_pods)"
printf '\n$ talosctl upgrade-k8s --to %s\n' "${FINAL}"
if ! "${ALIAS}" upgrade-k8s --to "${FINAL}" 2>&1 | tee alias.log; then
  fail "talosctl upgrade-k8s --to ${FINAL} failed"
fi
grep -q "kubectl get --raw /apis/${GROUP}/v1alpha1/kubernetesupgrades/" alias.log || fail "talosctl upgrade-k8s did not print the kubectl commands it waits with"
grep -qE "Kubernetes upgrade kubernetes-upgrade-[a-z0-9]+ succeeded" alias.log || fail "talosctl upgrade-k8s did not wait for the upgrade to succeed"
ALIAS_NAME="$(grep -oE 'Kubernetes upgrade kubernetes-upgrade-[a-z0-9]+ succeeded' alias.log | awk '{print $3}')"

check_no_diffs "${ALIAS_NAME}"
check_version "${FINAL}"
[[ "${FINAL}" == "${FIRST}" ]] || check_restart "${ALIAS_NAME}" "${FINAL}" "${PODS}"

cd /
rm -rf "${WORK}"
echo PASS > "${RESULT}"
printf '\ne2e-nodeapi-kubernetes-upgrade: PASS\n'
