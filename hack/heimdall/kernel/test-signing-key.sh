#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
set -euo pipefail
root=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export GITHUB_STEP_SUMMARY="$tmp/summary"
unset KERNEL_MODULE_SIGNING_PEM

"$root/signing-key.sh" "$tmp/first"
test "$(cat "$tmp/first/mode")" = ephemeral
grep -q 'ephemeral' "$tmp/summary"
test "$(stat -c %a "$tmp/first/signing.pem")" = 600
if "$root/signing-key.sh" "$tmp/first"; then
  echo 'existing key directory was overwritten' >&2
  exit 1
fi
export KERNEL_MODULE_SIGNING_PEM
KERNEL_MODULE_SIGNING_PEM=$(cat "$tmp/first/signing.pem")
export KERNEL_MODULE_CERTIFICATE="$tmp/first/certificate.pem"
"$root/signing-key.sh" "$tmp/reused"
test "$(cat "$tmp/reused/mode")" = persistent
cmp "$tmp/first/certificate.der" "$tmp/reused/certificate.der"
unset KERNEL_MODULE_SIGNING_PEM
"$root/signing-key.sh" "$tmp/second"
export KERNEL_MODULE_CERTIFICATE="$tmp/second/certificate.pem"
export KERNEL_MODULE_SIGNING_PEM
KERNEL_MODULE_SIGNING_PEM=$(cat "$tmp/first/signing.pem")
if "$root/signing-key.sh" "$tmp/unenrolled"; then
  echo 'unreviewed signing identity was accepted' >&2
  exit 1
fi
export KERNEL_MODULE_CERTIFICATE="$tmp/first/certificate.pem"
KERNEL_MODULE_SIGNING_PEM="$(openssl pkey -in "$tmp/first/signing.pem")
$(cat "$tmp/second/certificate.pem")"
export KERNEL_MODULE_SIGNING_PEM
if "$root/signing-key.sh" "$tmp/mismatch"; then
  echo 'mismatched key and certificate were accepted' >&2
  exit 1
fi
openssl req -new -newkey rsa:2048 -nodes -x509 -sha256 -days 2 \
  -subj '/CN=unsupported signing key/' -keyout "$tmp/small.key" -out "$tmp/small.pem" 2>/dev/null
KERNEL_MODULE_SIGNING_PEM="$(cat "$tmp/small.key" "$tmp/small.pem")"
export KERNEL_MODULE_CERTIFICATE="$tmp/small.pem"
if "$root/signing-key.sh" "$tmp/unsupported"; then
  echo 'a key outside the RSA-4096 policy was accepted' >&2
  exit 1
fi
export KERNEL_MODULE_SIGNING_PEM='invalid PEM'
if "$root/signing-key.sh" "$tmp/invalid"; then
  echo 'invalid secret silently fell back to ephemeral mode' >&2
  exit 1
fi
if grep -q 'PRIVATE KEY' "$tmp/summary" "$tmp/first/certificate.pem"; then
  echo 'private key was included in public output' >&2
  exit 1
fi
echo 'PASS: ephemeral, reuse, permissions, overwrite refusal, mismatch, enrollment, RSA-4096 policy and invalid-secret rejection'
