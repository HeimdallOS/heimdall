#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Lints the Go code that HeimdallOS writes with the stricter rules of
# .golangci-heimdall.yml, explained in docs/process/code-style.md.
#
# A file is ours when its header carries both the Apache-2.0 SPDX identifier
# and "Copyright The HeimdallOS Authors". golangci-lint works on packages, and
# most of our files sit in packages inherited from Talos, so the script lints
# the packages that hold our files and then keeps only the findings in our
# files. Code inherited from Talos stays under .golangci.yml alone.
#
# It also rejects a TODO, FIXME or XXX comment that does not name an issue.
#
# Usage:
#   hack/heimdall/lint-heimdall.sh [BASE] [HEAD]  lint our files changed since BASE
#   hack/heimdall/lint-heimdall.sh --all          lint all our files
#
# BASE defaults to origin/main and HEAD to HEAD; the files are read from the
# working tree, so HEAD must be checked out. GOLANGCI_LINT names the binary,
# which must be the version pinned in .custom-gcl.yml.

set -euo pipefail

CONFIG=.golangci-heimdall.yml
GOLANGCI_LINT="${GOLANGCI_LINT:-golangci-lint}"
HEADER_LINES=15
TODO_RE='\b(TODO|FIXME|XXX)\b'
ISSUE_RE='(#[0-9]+|/issues/[0-9]+)'

cd "$(git rev-parse --show-toplevel)"

# is_ours <path>: a hand-written Go file with the HeimdallOS Apache-2.0 header.
is_ours() {
  local path="$1" header
  case "${path}" in
    *.go) ;;
    *) return 1 ;;
  esac
  case "${path}" in
    vendor/*|*/vendor/*|*/testdata/*|*.pb.go|*.pb.gw.go|*_string.go|*_enumer.go|*zz_generated*) return 1 ;;
  esac
  [ -f "${path}" ] || return 1
  header="$(head -n "${HEADER_LINES}" "${path}")"
  grep -Eq 'SPDX-License-Identifier:[[:space:]]*Apache-2\.0' <<<"${header}" &&
    grep -Fq 'Copyright The HeimdallOS Authors' <<<"${header}"
}

candidate_files() {
  if [ "${1:-}" = "--all" ]; then
    git ls-files -- '*.go'
    return
  fi
  local base="${1:-origin/main}" head="${2:-HEAD}"
  git diff --name-only --diff-filter=ACMR "$(git merge-base "${base}" "${head}")" "${head}" -- '*.go'
}

files=()
while read -r path; do
  is_ours "${path}" && files+=("${path}")
done < <(candidate_files "$@")

if [ "${#files[@]}" -eq 0 ]; then
  echo "No HeimdallOS Go files to lint."
  exit 0
fi

echo "Linting ${#files[@]} HeimdallOS Go file(s) with ${CONFIG}."
errors=0

# Comments that promise work must point to the issue that tracks it.
for path in "${files[@]}"; do
  while IFS=: read -r line text; do
    if ! grep -Eq "${ISSUE_RE}" <<<"${text}"; then
      echo "::error file=${path},line=${line}::${path}:${line}: a TODO names the issue that tracks it, such as 'TODO(#123): ...'; file one or delete the comment"
      errors=$((errors + 1))
    fi
  done < <(grep -nE "//.*${TODO_RE}" "${path}" || true)
done

packages=()
while read -r dir; do
  packages+=("./${dir}")
done < <(printf '%s\n' "${files[@]}" | xargs -n1 dirname | sort -u)

report="$(mktemp)"
trap 'rm -f "${report}"' EXIT

status=0
"${GOLANGCI_LINT}" run --config "${CONFIG}" --show-stats=false --output.json.path "${report}" "${packages[@]}" || status=$?
# 1 means that issues were found; anything else means the run itself failed.
if [ "${status}" -ne 0 ] && [ "${status}" -ne 1 ]; then
  echo "::error::${GOLANGCI_LINT} failed with exit code ${status}" >&2
  exit "${status}"
fi

findings="$(jq -r '
  ($ARGS.positional | map({(.): true}) | add) as $ours
  | .Issues[]?
  | select($ours[.Pos.Filename])
  | "::error file=\(.Pos.Filename),line=\(.Pos.Line),col=\(.Pos.Column)::\(.Pos.Filename):\(.Pos.Line):\(.Pos.Column): \(.FromLinter): \(.Text)"
' "${report}" --args "${files[@]}")"

if [ -n "${findings}" ]; then
  echo "${findings}"
  errors=$((errors + $(wc -l <<<"${findings}")))
fi

if [ "${errors}" -gt 0 ]; then
  echo "${errors} problem(s) found; docs/process/code-style.md explains the rules." >&2
  exit 1
fi

echo "HeimdallOS Go code follows the code style."
