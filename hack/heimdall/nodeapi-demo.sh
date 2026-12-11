#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# TEMPORARY: the session recorded for the kubectl node API documentation.
# e2e-nodeapi.sh runs it under asciinema when NODEAPI_RECORD_DIR is set.

set -uo pipefail

KUBECTL="${KUBECTL:-kubectl}"
WORKER="$1"
CONTROLPLANE="$2"
WORK="$3"

show() {
  printf '\033[1;32m$\033[0m '
  local text="$*"
  for ((i = 0; i < ${#text}; i++)); do
    printf '%s' "${text:i:1}"
    sleep 0.03
  done
  printf '\n'
  sleep 0.5
  eval "${text//kubectl/${KUBECTL}}"
  sleep 2
  printf '\n'
}

cd "${WORK}"

show "kubectl get nodeinfos"
show "kubectl get nodeservices -l node.heimdallos.dev/name=${WORKER}"
show "kubectl get links -l node.heimdallos.dev/name=${WORKER}"
show "kubectl get etcdmembers"
show "kubectl get --raw /apis/node.heimdallos.dev/v1alpha1/nodeservices/${WORKER}.kubelet/log?tailLines=3"
show "cat reset.yaml"
show "kubectl create -f reset.yaml"
show "cat reset-confirmed.yaml"
show "kubectl create -f reset-confirmed.yaml --dry-run=server -o yaml"
show "kubectl create -f reset-controlplane.yaml --dry-run=server"
show "kubectl create -f reset-confirmed.yaml --as=system:serviceaccount:default:node-reader"
