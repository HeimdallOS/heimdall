#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Looks for the images, the catalog and the chart of a version in the registry.
#
#   check-published.sh public <version>   fails when somebody without an account can't pull one
#   check-published.sh absent <version>   fails when one is there, or when that can't be found out
#
# With GITHUB_TOKEN it also sees packages that are not public.
set -euo pipefail

mode="${1:-}"
version="${2:?say which version: vX.Y.Z}"
case "${mode}" in public) wanted=200 ;; absent) wanted=404 ;; *) sed -n '5,10s/^# \{0,1\}//p' "$0" >&2; exit 2 ;; esac

failed=""
for name in catalog catalog/node catalog/provisioner charts/heimdallos; do
  repository="heimdallos/${name}"
  tag="${version}"
  [[ "${name}" != charts/* ]] || tag="${version#v}"
  if [ "${mode}" = absent ] && [ -n "${GITHUB_TOKEN:-}" ]; then
    # ghcr.io takes the token of a workflow in this form. curl reads it from a pipe, so it is in no list of processes.
    token="$(printf '%s' "${GITHUB_TOKEN}" | base64 -w0)"
  else
    token="$(curl -sS "https://ghcr.io/token?scope=repository:${repository}:pull" | python3 -c 'import json, sys; print(json.load(sys.stdin).get("token", ""))')"
  fi
  code="$(curl -sS -o /dev/null -w '%{http_code}' -H @- \
    -H 'Accept: application/vnd.oci.image.index.v1+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json, application/vnd.docker.distribution.manifest.list.v2+json' \
    "https://ghcr.io/v2/${repository}/manifests/${tag}" <<<"Authorization: Bearer ${token}")"
  echo "${code} ghcr.io/${repository}:${tag}"
  [ "${code}" = "${wanted}" ] || failed=yes
done
[ -z "${failed}" ] || {
  case "${mode}" in
    public) echo "make the packages public in their settings on GitHub, then run this job again" >&2 ;;
    absent) echo "a published version does not change: 200 means that ${version} is there, so take the next number; any other code but 404 means that the registry gave no answer" >&2 ;;
  esac
  exit 1
}
