#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Keep dry-run publication names out of OS compatibility decisions."""
import re
import sys


def build_version(publication, dry_run, source_version):
    if not re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?", publication):
        raise ValueError("publication version must be a v-prefixed semantic version")
    if not dry_run:
        return publication
    candidate = re.fullmatch(r"v0\.0\.0-test\.([0-9]+)", publication)
    source = re.fullmatch(r"(v[1-9][0-9]*\.[0-9]+\.[0-9]+)(?:-[0-9A-Za-z.-]+)?", source_version)
    if not candidate or not source:
        raise ValueError("dry-run needs v0.0.0-test.N and a nonzero source release line")
    return f"{source[1]}-test.{candidate[1]}"


if __name__ == "__main__":
    if len(sys.argv) != 4 or sys.argv[2] not in {"true", "false"}:
        raise SystemExit("usage: build-version.py <publication-version> <true|false> <source-version>")
    try:
        print(build_version(sys.argv[1], sys.argv[2] == "true", sys.argv[3]))
    except ValueError as error:
        raise SystemExit(str(error)) from error
