#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Trial branch only: records the terminal session for the page "Patch a machine
# configuration and apply it" of the website, on the worker of an e2e run.
#
# Every command is typed and run for real.

set -uo pipefail

: "${TALOSCONFIG:?}"

OUT=/tmp/e2e/site
WORK=/tmp/e2e/site-work
TALOSCTL="${PWD}/_out/talosctl-linux-amd64"

rm -rf "${OUT}" "${WORK}"
mkdir -p "${OUT}" "${WORK}/bin" "${WORK}/home/.talos" "${WORK}/dir"
ln -s "${TALOSCTL}" "${WORK}/bin/talosctl"
cp "${TALOSCONFIG}" "${WORK}/home/.talos/config"
unset TALOSCONFIG
export HOME="${WORK}/home" PATH="${WORK}/bin:${PATH}" TERM=xterm-256color
cd "${WORK}/dir" || exit 1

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
  { cat "${WORK}/steps.sh"; cat; } > "${WORK}/${name}.sh"
  echo "==> recording ${name}"
  timeout -k 10 900 asciinema rec --overwrite --quiet --cols 120 --rows 36 --command "bash ${WORK}/${name}.sh" "${OUT}/${name}.cast"
}

# ---------------------------------------------------------------- files

cat > hosts.yaml <<'YAML'
apiVersion: v1alpha1
kind: StaticHostConfig
name: 172.20.1.1
hostnames:
  - gateway.lab
  - registry.lab
YAML

cat > hosts-replace.yaml <<'YAML'
apiVersion: v1alpha1
kind: StaticHostConfig
name: 172.20.1.1
hostnames:
  - $patch: replace
  - mirror.lab
YAML

cat > hosts-cp1.yaml <<'YAML'
apiVersion: v1alpha1
kind: StaticHostConfig
name: 172.20.1.2
hostnames:
  - cp1.lab
YAML

cat > hosts-json.yaml <<'YAML'
target:
  kind: StaticHostConfig
  name: 172.20.1.1
patch:
  - op: test
    path: /hostnames/0
    value: mirror.lab
  - op: replace
    path: /hostnames/0
    value: cache.lab
YAML

cat > hosts-json-ambiguous.yaml <<'YAML'
target:
  kind: StaticHostConfig
patch:
  - op: add
    path: /hostnames/-
    value: cache.lab
YAML

cat > certsans.yaml <<'YAML'
machine:
  certSANs:
    - worker-1.lab
YAML

cat > certsans-clear.yaml <<'YAML'
machine:
  certSANs:
    - $patch: replace
YAML

cat > certsans-append.yaml <<'YAML'
target:
  kind: v1alpha1
patch:
  - op: add
    path: /machine/certSANs/-
    value: worker-2.lab
YAML

cat > certsans-list.yaml <<'YAML'
target:
  kind: v1alpha1
patch:
  - op: add
    path: /machine/certSANs
    value:
      - worker-2.lab
YAML

cat > labels-wrong.yaml <<'YAML'
apiVersion: v1alpha1
kind: KubeNodeConfig
labels:
  $patch: replace
  rack: a1
YAML

cat > cleanup.yaml <<'YAML'
apiVersion: v1alpha1
kind: StaticHostConfig
name: 172.20.1.1
$patch: delete
---
apiVersion: v1alpha1
kind: StaticHostConfig
name: 172.20.1.2
$patch: delete
YAML

# ---------------------------------------------------------------- recordings

record replace-list <<'STEPS'
run "talosctl -n 172.20.1.3 version | grep Tag"
run "talosctl -n 172.20.1.3 patch machineconfig --patch @hosts.yaml"
run "talosctl -n 172.20.1.3 read /etc/hosts | grep lab"
run "cat hosts-replace.yaml"
run "talosctl -n 172.20.1.3 patch machineconfig --patch @hosts-replace.yaml --dry-run"
run "talosctl -n 172.20.1.3 patch machineconfig --patch @hosts-replace.yaml"
run "talosctl -n 172.20.1.3 read /etc/hosts | grep lab"
run "talosctl -n 172.20.1.3 patch machineconfig --patch @hosts-replace.yaml"
run "talosctl -n 172.20.1.3 read /etc/hosts | grep lab"
run "talosctl -n 172.20.1.3 patch machineconfig --patch @certsans.yaml"
run "talosctl -n 172.20.1.3 get machineconfig v1alpha1 -o jsonpath='{.spec}' | grep -A2 certSANs"
run "cat certsans-clear.yaml"
run "talosctl -n 172.20.1.3 patch machineconfig --patch @certsans-clear.yaml"
run "talosctl -n 172.20.1.3 get machineconfig v1alpha1 -o jsonpath='{.spec}' | grep -A2 certSANs"
run "cat labels-wrong.yaml"
run "talosctl -n 172.20.1.3 patch machineconfig --patch @labels-wrong.yaml"
STEPS

record json-patch <<'STEPS'
run "talosctl -n 172.20.1.3 patch machineconfig --patch @hosts-cp1.yaml"
run "talosctl -n 172.20.1.3 read /etc/hosts | grep lab"
run "cat hosts-json.yaml"
run "talosctl -n 172.20.1.3 patch machineconfig --patch @hosts-json.yaml"
run "talosctl -n 172.20.1.3 read /etc/hosts | grep lab"
run "talosctl -n 172.20.1.3 patch machineconfig --patch @hosts-json.yaml"
run "cat hosts-json-ambiguous.yaml"
run "talosctl -n 172.20.1.3 patch machineconfig --patch @hosts-json-ambiguous.yaml"
run "cat certsans-append.yaml"
run "talosctl -n 172.20.1.3 patch machineconfig --patch @certsans-append.yaml"
run "cat certsans-list.yaml"
run "talosctl -n 172.20.1.3 patch machineconfig --patch @certsans-list.yaml"
run "talosctl -n 172.20.1.3 get machineconfig v1alpha1 -o jsonpath='{.spec}' | grep -A2 certSANs"
run "talosctl -n 172.20.1.3 patch machineconfig --patch @certsans-clear.yaml --patch @cleanup.yaml"
STEPS

ls -l "${OUT}"
