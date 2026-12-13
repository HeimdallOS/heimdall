#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
set -euo pipefail
directory="${1:?provide the SBOM directory}"
vex="${2:?provide a maintained OpenVEX document}"
[[ -f "${vex}" ]] || { echo "missing maintained VEX: ${vex}" >&2; exit 1; }
shopt -s nullglob
sboms=("${directory}"/*.spdx.json)
(( ${#sboms[@]} > 0 )) || { echo "no SPDX SBOMs in ${directory}" >&2; exit 1; }
status=0
for sbom in "${sboms[@]}"; do
  output="${sbom%.spdx.json}"
  # Both scanners run for every image, including after an earlier finding or
  # scanner error. Any nonzero result prevents publication.
  grype_input="${sbom}"
  [[ ! -f "${output}.syft.json" ]] || grype_input="${output}.syft.json"
  grype "sbom:${grype_input}" --vex "${vex}" --only-fixed --fail-on high \
    --output json --file "${output}.grype.json" || status=1
  trivy sbom --vex "${vex}" --ignore-unfixed --severity HIGH,CRITICAL \
    --exit-code 1 --format json --output "${output}.trivy.json" "${sbom}" || status=1
done
exit "${status}"
