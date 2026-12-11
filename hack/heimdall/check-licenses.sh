#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Checks the commits between BASE and HEAD:
#   - every commit carries a DCO Signed-off-by line for its author;
#   - every new source file has the Apache-2.0 SPDX header;
#   - files copied or renamed from MPL-2.0 files keep the MPL-2.0 notice;
#   - modified MPL-2.0 files keep the MPL-2.0 notice.
#
# Usage: hack/heimdall/check-licenses.sh [BASE] [HEAD]
# BASE defaults to origin/main, HEAD defaults to HEAD.

set -euo pipefail

BASE="${1:-origin/main}"
HEAD="${2:-HEAD}"
MERGE_BASE="$(git merge-base "${BASE}" "${HEAD}")"

APACHE_RE='SPDX-License-Identifier:[[:space:]]*Apache-2\.0'
MPL_RE='Mozilla Public[[:space:]]*$|Mozilla Public License|SPDX-License-Identifier:[[:space:]]*MPL-2\.0'
HEADER_LINES=15

errors=0

fail() {
  echo "::error::$*" >&2
  errors=$((errors + 1))
}

# Source files that must carry a license header.
is_source() {
  local path="$1"
  case "${path}" in
    */testdata/*|testdata/*|vendor/*|*/vendor/*) return 1 ;;
    *.pb.go|*.pb.gw.go|*_string.go|*_string_linux.go|*_enumer.go|*zz_generated*) return 1 ;;
    *.go|*.sh|*.bash|*.py|*.proto|*.c|*.h|*.rs|*.ts|*.js|*.mjs) return 0 ;;
    Dockerfile|*/Dockerfile|*.Dockerfile|Makefile|*/Makefile|*.mk) return 0 ;;
  esac
  return 1
}

header_at() {
  # header_at <rev> <path>
  # head exits after HEADER_LINES lines, so git show of a large file is killed by SIGPIPE;
  # with pipefail that status would make a file with the right header look like it has none.
  { git show "$1:$2" 2>/dev/null || true; } | head -n "${HEADER_LINES}"
}

has_mpl() { header_at "$1" "$2" | grep -Eq "${MPL_RE}"; }
has_apache() { header_at "$1" "$2" | grep -Eq "${APACHE_RE}"; }

echo "Checking DCO sign-off for ${MERGE_BASE}..${HEAD}"
while read -r sha; do
  [ -z "${sha}" ] && continue
  author="$(git log -1 --format='%an <%ae>' "${sha}")"
  if ! git log -1 --format='%(trailers:key=Signed-off-by,valueonly)' "${sha}" | grep -Fqx "${author}"; then
    fail "commit ${sha:0:12} has no 'Signed-off-by: ${author}' line; amend it with 'git commit --amend --signoff'"
  fi
done < <(git rev-list --no-merges "${MERGE_BASE}..${HEAD}")

echo "Checking license headers for ${MERGE_BASE}..${HEAD}"
while IFS=$'\t' read -r status src dst; do
  case "${status}" in
    A)
      is_source "${src}" || continue
      if ! has_apache "${HEAD}" "${src}"; then
        fail "${src}: new files must start with 'SPDX-License-Identifier: Apache-2.0' (see LICENSING.md)"
      elif has_mpl "${HEAD}" "${src}"; then
        fail "${src}: a file cannot carry both the Apache-2.0 header and the MPL-2.0 notice"
      fi
      ;;
    C*|R*)
      is_source "${dst}" || continue
      if has_mpl "${MERGE_BASE}" "${src}" && ! has_mpl "${HEAD}" "${dst}"; then
        fail "${dst}: copied or renamed from the MPL-2.0 file ${src}, so it must keep the MPL-2.0 notice (see LICENSING.md)"
      fi
      ;;
    M)
      is_source "${src}" || continue
      if has_mpl "${MERGE_BASE}" "${src}" && ! has_mpl "${HEAD}" "${src}"; then
        fail "${src}: an MPL-2.0 file keeps its notice when modified; to move it to Apache-2.0, follow LICENSING.md"
      fi
      ;;
  esac
done < <(git diff --name-status -M -C --find-copies-harder "${MERGE_BASE}" "${HEAD}")

if [ "${errors}" -gt 0 ]; then
  echo "${errors} problem(s) found." >&2
  exit 1
fi

echo "DCO and license headers are in order."
