#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Render the pinned upstream kernel recipe into BuildKit secret-aware steps."""
import datetime
import json
import os
import pathlib
import re
import shlex
import sys
import subprocess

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


def pin_images(context):
    substitutions = (
        ("Pkgfile", "ghcr.io/siderolabs/bldr:v0.6.5", "KERNEL_BLDR_IMAGE"),
        ("base/pkg.yaml", "{{ .TOOLS_PREFIX }}tools:{{ .TOOLS_REV }}", "KERNEL_TOOLS_IMAGE"),
        ("kernel/prepare/pkg.yaml", "{{ .LLVM_IMAGE }}:{{ .TOOLS_REV }}", "KERNEL_LLVM_IMAGE"),
    )
    for relative, original, variable in substitutions:
        path = context / "upstream" / relative
        source = path.read_text()
        replacement = os.environ[variable]
        if not re.fullmatch(r"ghcr.io/siderolabs/[a-z]+:v[0-9.]+@sha256:[a-f0-9]{64}", replacement):
            raise ValueError(f"{variable}: expected a pinned upstream image")
        if replacement in source:
            continue
        if source.count(original) != 1:
            raise ValueError(f"{path}: upstream image reference changed; review the recipe")
        path.write_text(source.replace(original, replacement))


def source_sbom(context, arch):
    upstream = context / "upstream"
    variables = yaml.safe_load((upstream / "Pkgfile").read_text())["vars"]
    version = str(variables["linux_version"])
    commit = subprocess.check_output(
        ["git", "-C", str(upstream), "rev-parse", "HEAD"], text=True
    ).strip()
    epoch = int(subprocess.check_output(
        ["git", "-C", str(upstream), "show", "-s", "--format=%ct", "HEAD"]
    ))
    package_id = "SPDXRef-Package-linux"
    document = {
        "spdxVersion": "SPDX-2.3", "dataLicense": "CC0-1.0",
        "SPDXID": "SPDXRef-DOCUMENT", "name": f"heimdall-kernel-{arch}",
        "documentNamespace": f"https://heimdallos.github.io/spdx/kernel/{commit}/{arch}",
        "creationInfo": {
            "creators": ["Organization: The HeimdallOS Authors"],
            "created": datetime.datetime.fromtimestamp(epoch, datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        },
        "packages": [{
            "name": "linux", "SPDXID": package_id, "versionInfo": version,
            "downloadLocation": f"https://cdn.kernel.org/pub/linux/kernel/v{version.split('.')[0]}.x/linux-{version}.tar.xz",
            "checksums": [{"algorithm": "SHA256", "checksumValue": variables["linux_sha256"]}],
            "filesAnalyzed": False, "licenseDeclared": "GPL-2.0-only",
            "licenseConcluded": "NOASSERTION", "copyrightText": "NOASSERTION",
            "sourceInfo": f"Source archive checksum; recipe siderolabs/pkgs@{commit}; HeimdallOS configuration changes applied at build time.",
            "externalRefs": [{
                "referenceCategory": "SECURITY", "referenceType": "cpe23Type",
                "referenceLocator": f"cpe:2.3:o:linux:linux_kernel:{version}:*:*:*:*:*:*:*",
            }],
        }],
        "relationships": [{"spdxElementId": "SPDXRef-DOCUMENT", "relationshipType": "DESCRIBES", "relatedSpdxElement": package_id}],
    }
    (context / "kernel.spdx.json").write_text(json.dumps(document, indent=2) + "\n")


if __name__ == "__main__":
    context = pathlib.Path(sys.argv[1])
    arch = sys.argv[2]
    if arch not in ("amd64", "arm64"):
        raise SystemExit("expected amd64 or arm64")
    source_sbom(context, arch)
    pin_images(context)
    for stage in ("build", "kernel"):
        render(context, arch, stage)
