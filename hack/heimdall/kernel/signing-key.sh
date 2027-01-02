#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
set -euo pipefail

# Call with tracing disabled: the optional environment variable contains a key.
set +x
if [[ $# != 1 || -e $1 ]]; then
  echo 'usage: signing-key.sh <new private directory outside the build context>' >&2
  exit 2
fi
umask 077
mkdir -m 700 -p "$1"
key_dir=$(cd "$1" && pwd)
trap 'rm -f "$key_dir/key.pub" "$key_dir/cert.pub" "$key_dir/private.pem" "$key_dir/enrolled.der"' EXIT

mode=ephemeral
if [[ -n ${KERNEL_MODULE_SIGNING_PEM:-} ]]; then
  printf '%s\n' "$KERNEL_MODULE_SIGNING_PEM" > "$key_dir/signing.pem"
  mode=persistent
else
  openssl req -new -newkey rsa:4096 -nodes -x509 -sha256 -days 2 \
    -subj '/CN=HeimdallOS ephemeral kernel modules/' \
    -keyout "$key_dir/private.pem" -out "$key_dir/certificate.pem" 2>/dev/null
  cat "$key_dir/private.pem" "$key_dir/certificate.pem" > "$key_dir/signing.pem"
fi
unset KERNEL_MODULE_SIGNING_PEM
openssl pkey -in "$key_dir/signing.pem" -passin pass: -check -noout >/dev/null
openssl x509 -in "$key_dir/signing.pem" -out "$key_dir/certificate.pem"
openssl x509 -in "$key_dir/certificate.pem" -checkend 86400 -noout >/dev/null
openssl pkey -in "$key_dir/signing.pem" -passin pass: -pubout > "$key_dir/key.pub"
if ! LC_ALL=C openssl rsa -pubin -in "$key_dir/key.pub" -text -noout | grep -Fx 'Public-Key: (4096 bit)' >/dev/null; then
  echo 'module signing requires an RSA-4096 key' >&2
  exit 1
fi
openssl x509 -in "$key_dir/certificate.pem" -pubkey -noout > "$key_dir/cert.pub"
if ! cmp -s "$key_dir/key.pub" "$key_dir/cert.pub"; then
  echo 'module signing key does not match its certificate' >&2
  exit 1
fi
openssl x509 -in "$key_dir/certificate.pem" -outform DER -out "$key_dir/certificate.der"
if [[ $mode == persistent ]]; then
  enrolled=${KERNEL_MODULE_CERTIFICATE:?set KERNEL_MODULE_CERTIFICATE to the reviewed public PEM certificate}
  if grep -qE -- '^-----BEGIN ([A-Z]+ )?PRIVATE KEY-----' "$enrolled"; then
    echo 'enrolled certificate file contains a private key' >&2
    exit 1
  fi
  openssl x509 -in "$enrolled" -outform DER -out "$key_dir/enrolled.der"
  if ! cmp -s "$key_dir/enrolled.der" "$key_dir/certificate.der"; then
    echo 'signing identity differs from the reviewed public certificate' >&2
    exit 1
  fi
fi
openssl x509 -in "$key_dir/certificate.pem" -fingerprint -sha256 -noout
printf '%s\n' "$mode" > "$key_dir/mode"
if [[ $mode == ephemeral ]]; then
  echo '::notice::Ephemeral module signing key: this candidate cannot accept modules from another build.'
fi
if [[ -n ${GITHUB_STEP_SUMMARY:-} ]]; then
  {
    printf 'Module signing mode: **%s**.\n\n' "$mode"
    openssl x509 -in "$key_dir/certificate.pem" -fingerprint -sha256 -noout
    if [[ $mode == ephemeral ]]; then
      printf '\nTest candidate only. Keep the same key for both reproducibility builds and the extension test; delete it when the job ends.\n'
    fi
  } >> "$GITHUB_STEP_SUMMARY"
fi
