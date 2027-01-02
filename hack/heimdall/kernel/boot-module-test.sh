#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
set -euo pipefail
if [[ $# != 4 || ! -d $1 || ! -d $2 || ! $3 =~ ^(amd64|arm64)$ || -e $4 ]]; then
  echo 'usage: boot-module-test.sh <boot-assets-directory> <extension-directory> <amd64|arm64> <new-evidence-directory>' >&2
  exit 2
fi
assets=$(realpath "$1")
extension=$(realpath "$2")
arch=$3
mkdir -p "$4"
evidence=$(realpath "$4")
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
root="$work/root"
mkdir -p "$root"/{bin,dev,proc,sys,lib/modules,test}
cp /bin/busybox "$root/bin/"
for command in sh mount mkdir modprobe insmod rmmod grep cat reboot uname; do
  ln -s busybox "$root/bin/$command"
done
cp -a "$assets/modules/." "$root/lib/modules/"
release=$(cat "$assets/kernel.release")
module="$extension/rootfs/usr/lib/modules/$release/extra/v4l2loopback.ko"
python3 "$(dirname "$0")/verify-module.py" "$module" "$assets/module-signing.pem"
cp "$module" "$root/test/signed.ko"
# Negative fixtures are created only from the module that passed signature verification.
python3 - "$module" "$root/test/unsigned.ko" <<'PY'
import pathlib, struct, sys
contents = pathlib.Path(sys.argv[1]).read_bytes()
trailer = len(contents) - len(b"~Module signature appended~\n") - 12
length = struct.unpack(">I", contents[trailer + 8:trailer + 12])[0]
pathlib.Path(sys.argv[2]).write_bytes(contents[:trailer - length])
PY
openssl req -new -newkey rsa:4096 -nodes -x509 -days 1 -sha256 \
  -subj '/CN=untrusted module test key/' -keyout "$work/wrong.key" -out "$work/wrong.pem" 2>/dev/null
openssl cms -sign -binary -noattr -nocerts -md sha512 \
  -signer "$work/wrong.pem" -inkey "$work/wrong.key" \
  -in "$root/test/unsigned.ko" -outform DER -out "$work/wrong.der"
python3 - "$root/test/unsigned.ko" "$work/wrong.der" "$root/test/wrong.ko" <<'PY'
import pathlib, struct, sys
payload = pathlib.Path(sys.argv[1]).read_bytes()
signature = pathlib.Path(sys.argv[2]).read_bytes()
pathlib.Path(sys.argv[3]).write_bytes(payload + signature + struct.pack(
    ">BBBBB3xI", 0, 0, 2, 0, 0, len(signature)
) + b"~Module signature appended~\n")
PY
python3 "$(dirname "$0")/verify-module.py" "$root/test/wrong.ko" "$work/wrong.pem"
printf '%s\n' "$release" > "$root/test/expected-release"
cat > "$root/init" <<'INIT'
#!/bin/sh
export PATH=/bin
fail() { echo "FAIL: $*"; reboot -f; exit 1; }
mount -t devtmpfs devtmpfs /dev || fail devtmpfs
exec </dev/console >/dev/console 2>&1
mount -t proc proc /proc || fail proc
mount -t sysfs sysfs /sys || fail sysfs
[ "$(uname -r)" = "$(cat /test/expected-release)" ] || fail kernel-release
modprobe videodev || fail dependencies
insmod /test/signed.ko || fail signed-load
grep -q '^v4l2loopback ' /proc/modules || fail signed-missing
echo 'PASS: signed module loaded'
rmmod v4l2loopback || fail signed-unload
if insmod /test/unsigned.ko; then fail unsigned-accepted; fi
grep -q '^v4l2loopback ' /proc/modules && fail unsigned-present
echo 'PASS: unsigned module rejected'
if insmod /test/wrong.ko; then fail wrong-key-accepted; fi
grep -q '^v4l2loopback ' /proc/modules && fail wrong-key-present
echo 'PASS: wrong-key module rejected'
echo 'PASS: kernel module enforcement smoke test'
reboot -f
INIT
chmod 755 "$root/init"
# Uncompressed cpio also works when CONFIG_RD_GZIP is disabled.
(cd "$root" && find . -print0 | cpio --null -o -H newc) > "$work/initramfs.cpio"
case "$arch" in
  arm64) qemu=(qemu-system-aarch64 -machine virt,accel=tcg -cpu cortex-a72); console="ttyAMA0 earlycon=pl011,mmio32,0x09000000";;
  amd64) qemu=(qemu-system-x86_64 -machine q35,accel=tcg -cpu max); console=ttyS0;;
esac
"${qemu[0]}" --version > "$evidence/qemu-version.txt"
set +e
timeout --signal=TERM --kill-after=10s 10m "${qemu[@]}" -m 2048 -smp 2 \
  -display none -monitor none -serial "file:$evidence/serial.log" \
  -no-reboot -nic none -kernel "$assets/qemu-kernel" \
  -initrd "$work/initramfs.cpio" -append "console=$console rdinit=/init panic=-1" \
  < /dev/null > "$evidence/qemu.log" 2>&1
result=$?
set -e
cat "$evidence/qemu.log" "$evidence/serial.log"
[[ $result = 0 ]] || { echo "QEMU returned $result" >&2; exit 1; }
! grep -Fq 'FAIL:' "$evidence/serial.log"
grep -Fq 'PASS: kernel module enforcement smoke test' "$evidence/serial.log"
printf '%s\n' "$release" > "$evidence/kernel.release"
printf 'PASS: minimal guest loaded the signed module and rejected unsigned and wrong-key copies.\n'
