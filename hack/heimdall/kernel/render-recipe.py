#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Render the pinned upstream kernel recipe into BuildKit secret-aware steps."""
import pathlib
import re
import shlex
import sys

import yaml


def render(context, arch, name):
    path = context / "upstream/kernel" / name / "pkg.yaml"
    recipe = path.read_text().split("\nfinalize:", 1)[0]
    # Only the ordinary build branch is permitted, never KERNEL_TARGET overrides.
    recipe = re.sub(
        r"{{ if .BUILD_ARG_KERNEL_TARGET }}.*?{{ else }}(.*?){{ end }}",
        r"\1", recipe, flags=re.S,
    )
    pattern = r'{{ if eq .ARCH "aarch64"}}(.*?){{ else if eq .ARCH "x86_64" }}(.*?){{ else }}unsupported{{ end }}'
    recipe = re.sub(pattern, lambda m: m[1 if arch == "arm64" else 2], recipe)
    # SBOM version is resolved by upstream bldr, not by the shell renderer.
    recipe = recipe.replace("{{ .linux_version }}", "upstream")
    data = yaml.safe_load(recipe)
    header = """#!/bin/bash
    # Derived from siderolabs/pkgs kernel recipes; keep MPL-2.0 notices.
    # SPDX-License-Identifier: MPL-2.0
    # This Source Code Form is subject to the terms of the Mozilla Public
    # License, v. 2.0. See upstream/LICENSE.
    set -euo pipefail
    """
    output = header
    for step in data["steps"]:
        for key, value in step.get("env", {}).items():
            output += f"export {key}={shlex.quote(str(value))}\n"
        for phase in ("prepare", "build", "install"):
            if phase == "build" and name == "build":
                output += "bash /integration/configure.sh\n"
            for command in step.get(phase, []):
                output += command + "\n"
    (context / f"{name}.sh").write_text(output)


if __name__ == "__main__":
    context = pathlib.Path(sys.argv[1])
    arch = sys.argv[2]
    if arch not in ("amd64", "arm64"):
        raise SystemExit("expected amd64 or arm64")
    for stage in ("build", "kernel"):
        render(context, arch, stage)
