#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Verify a Linux module's appended signature against one expected certificate."""
import pathlib
import struct
import subprocess
import sys
import tempfile

MARKER = b"~Module signature appended~\n"


def verify(module, certificate):
    contents = module.read_bytes()
    if not contents.endswith(MARKER) or len(contents) < len(MARKER) + 12:
        raise ValueError(f"{module}: missing module signature")
    trailer = len(contents) - len(MARKER) - 12
    algo, digest, kind, signer_len, key_len, sig_len = struct.unpack(
        ">BBBBB3xI", contents[trailer:trailer + 12]
    )
    if (algo, digest, kind, signer_len, key_len) != (0, 0, 2, 0, 0):
        raise ValueError(f"{module}: unsupported signature descriptor")
    if sig_len == 0 or sig_len > trailer:
        raise ValueError(f"{module}: invalid signature length")
    with tempfile.TemporaryDirectory(prefix="module-signature-") as directory:
        work = pathlib.Path(directory)
        (work / "module").write_bytes(contents[:trailer - sig_len])
        (work / "signature.der").write_bytes(contents[trailer - sig_len:trailer])
        subprocess.run([
            "openssl", "cms", "-verify", "-binary", "-inform", "DER",
            "-nointern", "-noverify", "-certfile", str(certificate),
            "-in", str(work / "signature.der"), "-content", str(work / "module"),
            "-out", "/dev/null",
        ], check=True)
    print(f"Verified module signature: {module}")


if __name__ == "__main__":
    if len(sys.argv) != 3:
        raise SystemExit("usage: verify-module.py <module.ko> <expected-certificate.pem>")
    try:
        verify(pathlib.Path(sys.argv[1]), pathlib.Path(sys.argv[2]))
    except (ValueError, OSError, subprocess.CalledProcessError) as error:
        raise SystemExit(str(error)) from error
