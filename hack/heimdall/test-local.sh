#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Tests and lints Go packages in seconds, also on a Mac, without the build in Docker.
#
# The packages are compiled here, with the build cache of this computer. On a Mac, the tests of the
# packages that only exist for Linux then run in a small container, which needs no volumes.
#
# It doesn't replace `make unit-tests`: the tests in the container run without the race detector.
# The linter checks the files that we wrote and that differ from origin/main in your commits.
#
# Usage: hack/heimdall/test-local.sh [package ...], for example ./internal/app/nodeapi/...
# Without a package it takes nodeapi and the packages it works with. It needs Go, and Docker on a Mac.

set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/../.."

IMAGE="${IMAGE:-alpine:3}"

packages=("$@")
if (( ${#packages[@]} == 0 )); then
  packages=(
    ./internal/app/nodeapi
    ./internal/app/resources
    ./internal/app/storaged
    ./internal/app/machined/pkg/system/services
    ./pkg/machinery/role
  )
fi

list="$(GOOS=linux go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.Dir}}{{end}}' "${packages[@]}")"
root="$(go env GOMOD)"
root="${root%/go.mod}"

here=()
linux=()
while IFS= read -r dir; do
  [[ -n "${dir}" ]] || continue
  package="./${dir#"${root}/"}"
  if go vet "${package}" > /dev/null 2>&1; then here+=("${package}"); else linux+=("${package}"); fi
done <<< "${list}"

if (( ${#here[@]} + ${#linux[@]} == 0 )); then
  echo "test-local: these packages have no tests: ${packages[*]}" >&2
  exit 1
fi

if (( ${#here[@]} > 0 )); then
  go test -race "${here[@]}"
fi

if (( ${#linux[@]} > 0 )); then
  if [[ "$(go env GOOS)" == linux ]]; then
    # it builds on Linux, so this is a real error of the package
    go vet "${linux[@]}"
  fi

  out="$(mktemp -d)"
  arch="$(go env GOARCH)"
  : > "${out}/run.sh"

  for i in "${!linux[@]}"; do
    CGO_ENABLED=0 GOOS=linux GOARCH="${arch}" go vet "${linux[i]}"
    CGO_ENABLED=0 GOOS=linux GOARCH="${arch}" go test -c -o "${out}/${i}.test" "${linux[i]}"
    echo "cd '/src/${linux[i]#./}' && echo '${linux[i]}' && /tests/${i}.test -test.timeout=5m || failed=1" >> "${out}/run.sh"
  done

  # shellcheck disable=SC2016
  echo 'exit ${failed:-0}' >> "${out}/run.sh"
  docker run --rm --platform "linux/${arch}" -v "${out}:/tests:ro" -v "${PWD}:/src:ro" "${IMAGE}" sh /tests/run.sh || failed=1
  rm -rf "${out}"
  [[ -z "${failed:-}" ]] || exit 1
fi

# the same linter as in CI, built once: another version finds other things
name="golangci-lint-$(go env GOOS)-$(git hash-object .custom-gcl.yml go.mod | git hash-object --stdin | cut -c1-12)"
export GOLANGCI_LINT="${PWD}/_out/${name}"

if [[ ! -x "${GOLANGCI_LINT}" ]]; then
  mkdir -p _out
  go build -o _out/golangci-lint-builder github.com/golangci/golangci-lint/v2/cmd/golangci-lint
  _out/golangci-lint-builder custom --destination _out --name "${name}"
  rm _out/golangci-lint-builder
fi

# lint-heimdall.sh needs bash 4, and macOS comes with bash 3
for bash in bash /opt/homebrew/bin/bash /usr/local/bin/bash; do
  if "${bash}" -c 'declare -A x' 2> /dev/null; then
    GOOS=linux exec "${bash}" hack/heimdall/lint-heimdall.sh
  fi
done

echo "test-local: the linter needs bash 4 or newer: brew install bash" >&2
exit 1
