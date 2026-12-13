#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Hash imager kernel bytes from a streamed rootfs, without extracting files."""
import hashlib
import json
import re
import sys
import tarfile
import urllib.parse

image = sys.argv[1]
match = re.fullmatch(r"ghcr.io/heimdallos/imager(?:[:][^@]+)?@(sha256:[0-9a-f]{64})", image)
if not match:
    raise SystemExit("expected a digest-pinned HeimdallOS imager")
kernels = {}
with tarfile.open(fileobj=sys.stdin.buffer, mode="r|*") as archive:
    for member in archive:
        name = member.name.removeprefix("./").lstrip("/")
        if name not in {"usr/install/amd64/vmlinuz", "usr/install/arm64/vmlinuz"}:
            continue
        if not member.isfile() or name in kernels:
            raise SystemExit("kernel path is not a unique regular file")
        stream = archive.extractfile(member)
        digest = hashlib.sha256()
        while chunk := stream.read(1024 * 1024):
            digest.update(chunk)
        kernels[name] = digest.hexdigest()
if not kernels:
    raise SystemExit("image contains no expected kernel assets")
print(json.dumps({"image": "pkg:oci/imager@" + match[1] + "?repository_url=" + urllib.parse.quote("ghcr.io/heimdallos/imager", safe=""), "kernels": kernels}))
