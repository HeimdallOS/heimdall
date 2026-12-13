#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
set -euo pipefail
if [[ $# != 3 || ! -f $1 || -e $3 ]]; then
  echo 'usage: boot-arm64-image.sh <raw-image-file> <expected-kernel-release> <new-evidence-directory>' >&2
  exit 2
fi
raw=$(realpath "$1")
expected=$2
mkdir -p "$3"
evidence=$(realpath "$3")
firmware=${AAVMF_CODE:-/usr/share/AAVMF/AAVMF_CODE.fd}
test -f "$firmware"
# The temporary overlay contains all guest writes; the input image stays unchanged.
qemu-img create -f qcow2 -F raw -b "$raw" "$evidence/guest.qcow2"
: > "$evidence/serial.log"
qemu-system-aarch64 -machine virt,accel=tcg -cpu cortex-a72 -smp 2 -m 3072 \
  -bios "$firmware" -display none -monitor none -serial "file:$evidence/serial.log" -no-reboot \
  -drive "if=none,file=$evidence/guest.qcow2,format=qcow2,id=os" \
  -device virtio-blk-pci,drive=os \
  -netdev user,id=net -device virtio-net-pci,netdev=net \
  < /dev/null > "$evidence/qemu.log" 2>&1 &
qemu_pid=$!
cleanup() {
  kill "$qemu_pid" 2>/dev/null || true
  wait "$qemu_pid" 2>/dev/null || true
  rm -f "$evidence/guest.qcow2"
}
trap cleanup EXIT
for ((attempt=0; attempt<180; attempt++)); do
  if grep -Fq "Linux version $expected " "$evidence/serial.log" && \
     grep -Fq 'server certificate issued' "$evidence/serial.log"; then
    printf 'PASS: expected arm64 kernel reached the maintenance API certificate stage on QEMU virt.\n'
    printf 'This does not test Raspberry Pi firmware or physical peripherals.\n'
    exit 0
  fi
  if ! kill -0 "$qemu_pid" 2>/dev/null; then
    echo 'QEMU exited before the maintenance API certificate stage' >&2
    exit 1
  fi
  sleep 5
done
echo 'arm64 image did not reach the expected kernel and maintenance API stage within 15 minutes' >&2
exit 1
