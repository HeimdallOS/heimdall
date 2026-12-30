#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""List the files of a root filesystem that link OpenSSL, with their hashes and imports.

usage: libcrypto-inventory.py <rootfs.tar> <sbom-version> <arch>

It prints one JSON line. A reviewed copy of this inventory is the evidence that no
program in the image reaches a given OpenSSL function; release-vex.py applies the
assessment only to a build whose inventory is identical.
"""

import hashlib
import json
import struct
import sys
import tarfile

OPENSSL_LIBRARIES = ("libcrypto.so", "libssl.so")

SHT_DYNSYM = 11
DT_NEEDED = 1
SHN_UNDEF = 0


def dynamic_info(data):
    """Return the DT_NEEDED entries and undefined dynamic symbols of a 64-bit little-endian ELF."""
    if data[:4] != b"\x7fELF" or data[4] != 2 or data[5] != 1:
        return None
    shoff, = struct.unpack_from("<Q", data, 0x28)
    shentsize, shnum = struct.unpack_from("<HH", data, 0x3A)
    sections = [struct.unpack_from("<IIQQQQIIQQ", data, shoff + i * shentsize) for i in range(shnum)]
    needed, imports = [], []
    for _name, kind, _flags, _addr, offset, size, link, _info, _align, entsize in sections:
        if kind == 6:  # SHT_DYNAMIC
            strtab = sections[link]
            for at in range(offset, offset + size, 16):
                tag, value = struct.unpack_from("<qQ", data, at)
                if tag == 0:
                    break
                if tag == DT_NEEDED:
                    needed.append(cstring(data, strtab[4] + value))
        if kind == SHT_DYNSYM:
            strtab = sections[link]
            for at in range(offset + entsize, offset + size, entsize):
                name, _info, _other, shndx = struct.unpack_from("<IBBH", data, at)
                if shndx == SHN_UNDEF and name:
                    imports.append(cstring(data, strtab[4] + name))
    return needed, imports


def cstring(data, at):
    return data[at:data.index(b"\0", at)].decode()


def inventory(archive):
    """Inventory the regular files of a root filesystem tar archive."""
    files, libraries = {}, {}
    for member in archive:
        if not member.isfile():
            continue
        relative = member.name.removeprefix("./").lstrip("/")
        name = relative.rsplit("/", 1)[-1]
        data = archive.extractfile(member).read()
        if name.startswith(OPENSSL_LIBRARIES):
            libraries[relative] = hashlib.sha256(data).hexdigest()
        info = dynamic_info(data)
        if info is None:
            continue
        needed, imports = info
        linked = sorted(n for n in needed if n.startswith(OPENSSL_LIBRARIES))
        if linked:
            files[relative] = {
                "sha256": hashlib.sha256(data).hexdigest(),
                "needed": linked,
                "imports": sorted(set(imports)),
            }
    return {"files": dict(sorted(files.items())), "libraries": dict(sorted(libraries.items()))}


if __name__ == "__main__":
    if len(sys.argv) != 4:
        raise SystemExit(__doc__.strip().splitlines()[2])
    with tarfile.open(sys.argv[1], mode="r|*") as rootfs:
        print(json.dumps({"sbom_version": sys.argv[2], "arch": sys.argv[3], "inventory": inventory(rootfs)}))
