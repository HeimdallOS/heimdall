#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Trial branch only: records what upgrade-k8s does when a manifest of the node was not downloaded, for
# the page "Upgrade Kubernetes" of the website. It runs on the control plane node of an e2e run.
#
# Every command is typed and run for real. The script fails if the check does not protect the object.

set -uo pipefail

: "${TALOSCONFIG:?}" "${KUBECONFIG:?}"

OUT=/tmp/e2e/site
WORK=/tmp/e2e/site-work
KUBECTL="$(command -v "${KUBECTL:-kubectl}")"

rm -rf "${OUT}" "${WORK}"
mkdir -p "${OUT}" "${WORK}/bin" "${WORK}/home/.talos" "${WORK}/home/.kube" "${WORK}/dir" "${WORK}/www"
ln -s "${PWD}/_out/talosctl-linux-amd64" "${WORK}/bin/talosctl"
ln -s "${KUBECTL}" "${WORK}/bin/kubectl"
cp "${TALOSCONFIG}" "${WORK}/home/.talos/config"
cp "${KUBECONFIG}" "${WORK}/home/.kube/config"
unset TALOSCONFIG KUBECONFIG
export HOME="${WORK}/home" PATH="${WORK}/bin:${PATH}" TERM=xterm-256color
cd "${WORK}/dir" || exit 1

NODE=172.20.1.2
VERSION="$(kubectl version -o json | python3 -c 'import json, sys; print(json.load(sys.stdin)["serverVersion"]["gitVersion"].lstrip("v"))')"

serve() { python3 -m http.server 8099 --bind 172.20.1.1 --directory "${WORK}/www" >/dev/null 2>&1 & SERVER=$!; }
fail() { echo "record-site-upgrade-k8s: FAIL: $*" >&2; ls -l "${OUT}"; exit 1; }

# until_ok <seconds> <command...>
until_ok() {
  local deadline=$((SECONDS + $1)); shift
  until "$@" >/dev/null 2>&1; do ((SECONDS < deadline)) || return 1; sleep 3; done
}

cat > "${WORK}/steps.sh" <<'STEPS'
# Prints every command as if typed, then runs it.
run() {
  printf '\033[1;32m$\033[0m '
  local text="$*" i
  for ((i = 0; i < ${#text}; i++)); do
    printf '%s' "${text:i:1}"
    sleep 0.02
  done
  printf '\n'
  eval "$@" || true
  sleep 1.5
}
STEPS

record() {
  local name="$1"
  { cat "${WORK}/steps.sh"; sed "s/@NODE@/${NODE}/g; s/@VERSION@/${VERSION}/g"; } > "${WORK}/${name}.sh"
  echo "==> recording ${name}"
  timeout -k 10 900 asciinema rec --overwrite --quiet --cols 120 --rows 36 --command "bash ${WORK}/${name}.sh" "${OUT}/${name}.cast"
}

cat > "${WORK}/www/dashboards.yaml" <<'YAML'
apiVersion: v1
kind: ConfigMap
metadata:
  name: dashboards
  namespace: default
data:
  theme: dark
YAML

cat > dashboards.yaml <<'YAML'
apiVersion: v1alpha1
kind: KubeExternalManifestConfig
name: dashboards
url: http://172.20.1.1:8099/dashboards.yaml
YAML

cat > dashboards-off.yaml <<'YAML'
apiVersion: v1alpha1
kind: KubeExternalManifestConfig
name: dashboards
$patch: delete
YAML

# The node downloads the manifest and creates its object.
serve
talosctl -n "${NODE}" patch machineconfig --patch @dashboards.yaml
until_ok 300 kubectl get configmap dashboards || fail "the node did not create the object"

# The server is gone when the node downloads the manifest again after a reboot.
kill "${SERVER}"
talosctl -n "${NODE}" reboot --timeout 10m
until_ok 600 kubectl get --raw /readyz || fail "Kubernetes did not come back"
until_ok 300 bash -c "talosctl -n ${NODE} get manifests | grep -q core-dns" || fail "the node has no default manifests"
until_ok 300 bash -c "talosctl -n ${NODE} logs controller-runtime | grep -q 'error downloading'" || fail "the node did not try to download the manifest"

record missing-manifest <<'STEPS'
run "cat dashboards.yaml"
run "kubectl get configmap dashboards"
run "talosctl -n @NODE@ upgrade-k8s --to @VERSION@"
run "talosctl -n @NODE@ logs controller-runtime | grep 'error downloading' | tail -n 1"
run "talosctl -n @NODE@ upgrade-k8s --to @VERSION@ --dry-run | grep -v unchanged"
run "kubectl get configmap dashboards"
STEPS

kubectl get configmap dashboards || fail "the object is gone, although the check should have protected it"

# Removing the manifest on purpose still deletes the object.
record removed-manifest <<'STEPS'
run "cat dashboards-off.yaml"
run "talosctl -n @NODE@ patch machineconfig --patch @dashboards-off.yaml"
sleep 5
run "talosctl -n @NODE@ upgrade-k8s --to @VERSION@ | grep -vE 'skipped|unchanged'"
run "kubectl get configmap dashboards"
STEPS

kubectl get configmap dashboards && fail "the object is still there, although its manifest was removed"

ls -l "${OUT}"
