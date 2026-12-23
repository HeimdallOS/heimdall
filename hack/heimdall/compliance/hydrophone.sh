#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
set -euo pipefail

results="${1:?usage: $0 <results-dir>}"
mkdir -p "${results}"
version="$(kubectl version -o json | jq -r .serverVersion.gitVersion)"
# Do not fall back after a failed test: that would hide the original result.
# Sonobuoy is selected explicitly in workflow_dispatch for runner problems.
status=0
timeout --signal=TERM --kill-after=60s 300m hydrophone \
  --conformance --conformance-image "registry.k8s.io/conformance:${version}" \
  --output-dir "${results}" --progress-status-interval 1m || status=$?
printf '%s\n' "${status}" > "${results}/exit-code"
exit "${status}"
