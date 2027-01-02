#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
set -euo pipefail
if [[ $# != 2 || $EUID != 0 || ! -f $1 || -e $2 ]]; then
  echo 'usage (as root): check-rpi5-image.sh <raw-image-file> <new-evidence-directory>' >&2
  exit 2
fi
raw=$(realpath "$1")
mkdir -p "$2"
evidence=$(realpath "$2")
work=$(mktemp -d)
loop_device=''
cleanup() {
  mountpoint -q "$work/efi" && umount "$work/efi"
  [[ -z $loop_device ]] || losetup -d "$loop_device"
  rm -rf "$work"
}
trap cleanup EXIT
sfdisk --verify "$raw"
sfdisk --json "$raw" > "$evidence/partitions.json"
python3 - "$evidence/partitions.json" <<'PYJSON'
import json
import sys
with open(sys.argv[1]) as stream:
    table = json.load(stream)["partitiontable"]
if table["label"] != "gpt" or table["sectorsize"] != 512:
    raise SystemExit("expected a GPT image with 512-byte sectors")
PYJSON
loop_device=$(losetup --find --show --partscan --read-only "$raw")
udevadm settle --timeout=30
lsblk -rno PATH,PARTLABEL,FSTYPE "$loop_device" > "$evidence/partitions.txt"
efi_device=$(awk '$2 == "EFI" {print $1}' "$evidence/partitions.txt")
[[ -n $efi_device && $efi_device != *$'\n'* ]] || { echo 'image must have exactly one EFI partition' >&2; exit 1; }
mkdir "$work/efi"
mount -o ro "$efi_device" "$work/efi"
find "$work/efi" -type f -printf '%P\n' | sort > "$evidence/efi-files.txt"
test -s "$work/efi/config.txt"
test -s "$work/efi/u-boot.bin"
grep -Eq '^kernel=u-boot.bin\s*$' "$work/efi/config.txt"
grep -Eq '^arm_64bit=1\s*$' "$work/efi/config.txt"
test -s "$work/efi/EFI/BOOT/BOOTAA64.EFI"
python3 - "$work/efi/EFI/BOOT/BOOTAA64.EFI" <<'PYPE'
import pathlib
import struct
import sys
image = pathlib.Path(sys.argv[1]).read_bytes()
if len(image) < 64 or image[:2] != b"MZ":
    raise SystemExit("EFI loader lacks a DOS header")
offset = struct.unpack_from("<I", image, 60)[0]
if offset < 64 or offset + 6 > len(image) or image[offset:offset+4] != b"PE\0\0":
    raise SystemExit("EFI loader lacks a PE header")
if struct.unpack_from("<H", image, offset + 4)[0] != 0xaa64:
    raise SystemExit("EFI loader is not arm64")
PYPE
pi5_dtb=$(find "$work/efi" -name 'bcm2712*-rpi-5-b.dtb' -print -quit)
test -n "$pi5_dtb"
test "$(od -An -tx1 -N4 "$pi5_dtb" | tr -d ' \n')" = d00dfeed
fdtget "$pi5_dtb" / compatible | grep -Fq raspberrypi,5-model-b
cm5_dtb="$work/efi/bcm2712-rpi-cm5-cm5io.dtb"
test -s "$cm5_dtb"
fdtget "$cm5_dtb" / compatible | grep -Fq raspberrypi,5-compute-module
cp "$work/efi/config.txt" "$evidence/config.txt"
printf 'PASS: partition table, EFI partition, Pi 5/CM5 device trees, U-Boot and arm64 EFI loader exist.\n'
printf 'Structure only; this does not establish hardware boot or kernel/firmware compatibility.\n'
