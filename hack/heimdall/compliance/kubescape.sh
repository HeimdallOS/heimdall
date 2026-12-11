#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Scans the cluster with Kubescape against the NSA-CISA hardening guidance,
# MITRE ATT&CK and the CIS Kubernetes Benchmark frameworks, one JSON file per
# framework.
#
# Usage: hack/heimdall/compliance/kubescape.sh <results-dir>

set -euo pipefail

RESULTS_DIR="${1:?usage: $0 <results-dir>}"
FRAMEWORKS="${KUBESCAPE_FRAMEWORKS:-nsa mitre cis-v1.12.0}"

mkdir -p "${RESULTS_DIR}"

status=0
for framework in ${FRAMEWORKS}; do
  if ! kubescape scan framework "${framework}" \
    --format json --output "${RESULTS_DIR}/${framework}.json"; then
    echo "kubescape: the scan with framework ${framework} failed" >&2
    status=1
  fi
done

exit "${status}"
