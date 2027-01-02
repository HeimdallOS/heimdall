#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# The runner copies both releases to its own registry before it creates
# the cluster. Only the upgrade and the checks run under the recorder.
set -euo pipefail

from=1.37.0
to=1.38.0
mirror="${IMAGE_REGISTRY:?missing cluster registry}/upgrade"
components=(kube-apiserver kube-controller-manager kube-scheduler kube-proxy)

prepare() {
  local component source version
  for component in "${components[@]}" kubelet; do
    source="registry.k8s.io/${component}"
    if [[ "${component}" == kubelet ]]; then
      source=ghcr.io/siderolabs/kubelet
    fi
    for version in "${from}" "${to}"; do
      crane copy --platform linux/amd64 "${source}:v${version}" "${LOCAL_REGISTRY:?}/upgrade/${component}:v${version}"
    done
  done

  cat >_out/upgrade-kubelet.yaml <<PATCH
apiVersion: v1alpha1
kind: KubeletConfig
image: ${mirror}/kubelet:v${from}
PATCH
  cat >_out/upgrade-controlplane.yaml <<PATCH
apiVersion: v1alpha1
kind: KubeAPIServerConfig
image: ${mirror}/kube-apiserver:v${from}
---
apiVersion: v1alpha1
kind: KubeControllerManagerConfig
image: ${mirror}/kube-controller-manager:v${from}
---
apiVersion: v1alpha1
kind: KubeSchedulerConfig
image: ${mirror}/kube-scheduler:v${from}
---
apiVersion: v1alpha1
kind: KubeProxyConfig
image: ${mirror}/kube-proxy:v${from}
PATCH
}

check_images() {
  local version="$1" component images node actual
  for component in "${components[@]}"; do
    images="$("${KUBECTL}" -n kube-system get pods -l "k8s-app=${component}" -o json |
      jq -r --arg name "${component}" '.items[].spec.containers[] | select(.name == $name) | .image' | sort -u)"
    printf '%s: %s\n' "${component}" "${images}"
    [[ "${images}" == "${mirror}/${component}:v${version}" ]] || return 1
  done

  for node in 172.20.1.2 172.20.1.3; do
    actual="$("${TALOSCTL}" -n "${node}" get kubeletspec -o jsonpath='{.spec.image}')"
    printf 'kubelet on %s: %s\n' "${node}" "${actual}"
    [[ "${actual}" == "${mirror}/kubelet:v${version}" ]] || return 1
  done
}

case "${1:-}" in
  --prepare)
    prepare
    ;;
  --from)
    echo "${from}"
    ;;
  --capture)
    check_images "${from}"
    echo "$ talosctl upgrade-k8s --to ${to}"
    timeout 30m "${TALOSCTL}" upgrade-k8s --to "${to}"
    "${KUBECTL}" -n kube-system rollout status daemonset/kube-proxy --timeout=5m
    "${KUBECTL}" wait nodes --all --for=condition=Ready --timeout=5m
    "${KUBECTL}" get nodes
    check_images "${to}"
    # asciinema 2 does not forward the exit status of the recorded command.
    echo PASS >/tmp/e2e/upgrade-k8s.result
    ;;
  *)
    : >/tmp/e2e/upgrade-k8s.result
    asciinema rec --quiet --overwrite --cols 140 --rows 36 \
      --command 'bash hack/heimdall/e2e-upgrade-k8s.sh --capture' /tmp/e2e/upgrade-k8s.cast
    grep -Fx PASS /tmp/e2e/upgrade-k8s.result
    ;;
esac
