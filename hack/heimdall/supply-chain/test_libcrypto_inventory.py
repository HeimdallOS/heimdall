# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
import importlib.util
from pathlib import Path
import shutil
import sys
import tarfile
import tempfile
import unittest

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location("libcrypto_inventory", HERE / "libcrypto-inventory.py")
inventory = importlib.util.module_from_spec(spec)
sys.argv, argv = ["libcrypto-inventory.py"], sys.argv
spec.loader.exec_module(inventory)
sys.argv = argv


class LibcryptoInventory(unittest.TestCase):
    def test_reads_the_libraries_and_imports_of_a_dynamic_executable(self):
        needed, imports = inventory.dynamic_info(Path(sys.executable).resolve().read_bytes())
        self.assertTrue(any(name.startswith("libc.so") for name in needed))
        self.assertIn("malloc", imports)

    def test_lists_only_files_that_link_openssl(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "usr/bin").mkdir(parents=True)
            shutil.copy(Path(sys.executable).resolve(), root / "usr/bin/python")
            (root / "usr/lib").mkdir()
            (root / "usr/lib/libcrypto.so.4").write_bytes(b"not an ELF file")
            (root / "usr/lib/libcrypto.so").symlink_to("libcrypto.so.4")
            with tarfile.open(root / "rootfs.tar", "w") as archive:
                archive.add(root / "usr", arcname="./usr")
            with tarfile.open(root / "rootfs.tar", "r|*") as archive:
                result = inventory.inventory(archive)
        self.assertEqual(result["files"], {})
        self.assertEqual(list(result["libraries"]), ["usr/lib/libcrypto.so.4"])

    def test_ignores_files_that_are_not_elf(self):
        self.assertIsNone(inventory.dynamic_info(b"#!/bin/sh\n"))


if __name__ == "__main__":
    unittest.main()
