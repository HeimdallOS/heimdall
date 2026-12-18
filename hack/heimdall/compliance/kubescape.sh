#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
# Scan all available requested frameworks against the same cluster snapshot.
set -euo pipefail
RESULTS_DIR="${1:?usage: $0 <results-dir>}"
FRAMEWORKS="${KUBESCAPE_FRAMEWORKS:-nsa,mitre,cis-v1.12.0}"
mkdir -p "${RESULTS_DIR}"
printf '%s\n' "${FRAMEWORKS}" > "${RESULTS_DIR}/frameworks"
status=0
kubescape scan framework "${FRAMEWORKS}" \
  --format json --output "${RESULTS_DIR}/results.json" || status=$?
printf '%s\n' "${status}" > "${RESULTS_DIR}/exit-code"
exit "${status}"
