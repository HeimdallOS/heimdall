#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Runs the Kubernetes conformance tests with Sonobuoy and saves the results.
# Only the e2e plugin runs: the systemd-logs plugin reads the systemd
# journal, which HeimdallOS nodes do not have.
#
# Usage: hack/heimdall/compliance/sonobuoy.sh <results-dir>
#
# Settings, from the environment:
#   KUBECONFIG     the cluster to test
#   SONOBUOY_MODE  full (default) or quick
#   SONOBUOY_TIMEOUT_MINUTES  how long to wait for the tests, 300 by default

set -euo pipefail

RESULTS_DIR="${1:?usage: $0 <results-dir>}"
MODE="${SONOBUOY_MODE:-full}"
TIMEOUT_MINUTES="${SONOBUOY_TIMEOUT_MINUTES:-300}"

mkdir -p "${RESULTS_DIR}"
echo "${MODE}" > "${RESULTS_DIR}/mode"

sonobuoy delete --wait >/dev/null 2>&1 || true
case "${MODE}" in
  full) sonobuoy run --plugin e2e --e2e-focus '\[Conformance\]' --e2e-skip '' ;;
  quick) sonobuoy run --plugin e2e --mode quick ;;
  *) echo "sonobuoy: mode must be full or quick" >&2; exit 2 ;;
esac

# Print one status line a minute instead of a spinner, so the job log shows
# progress without filling up.
deadline=$(( $(date +%s) + TIMEOUT_MINUTES * 60 ))
while true; do
  # Before the aggregator starts, Sonobuoy may print a progress message
  # instead of JSON. Keep waiting without feeding that message to jq.
  if ! status="$(sonobuoy status --json 2>/dev/null)" || ! jq -e 'type == "object"' <<< "${status}" >/dev/null 2>&1; then
    status='{"status":"starting"}'
  fi
  state="$(jq -r '.status // "unknown"' <<< "${status}")"
  progress="$(jq -r '[.plugins[]? | select(.plugin == "e2e") | .progress | "\(.completed // 0) done, \(.failures // [] | length) failed of \(.total // 0)"] | first // ""' <<< "${status}")"
  echo "$(date -u +%H:%M:%S) sonobuoy ${state} ${progress}"

  case "${state}" in
    complete|failed) break ;;
  esac

  if (( $(date +%s) > deadline )); then
    echo "sonobuoy: the tests did not finish in ${TIMEOUT_MINUTES} minutes" >&2
    sonobuoy status || true
    break
  fi

  sleep 60
done

tarball="$(sonobuoy retrieve "${RESULTS_DIR}")"
mv "${tarball}" "${RESULTS_DIR}/sonobuoy.tar.gz"

sonobuoy results "${RESULTS_DIR}/sonobuoy.tar.gz" --plugin e2e | tee "${RESULTS_DIR}/results.txt"
sonobuoy results "${RESULTS_DIR}/sonobuoy.tar.gz" --plugin e2e --mode detailed > "${RESULTS_DIR}/detailed.jsonl"

mkdir -p "${RESULTS_DIR}/plugin"
tar -xzf "${RESULTS_DIR}/sonobuoy.tar.gz" -C "${RESULTS_DIR}/plugin" --wildcards 'plugins/e2e/results/global/*' || true

sonobuoy delete --wait >/dev/null 2>&1 || true
