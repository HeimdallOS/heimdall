#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
set -euo pipefail
cd /src
while IFS= read -r patch_name; do
  [[ -z $patch_name || $patch_name == \#* ]] && continue
  [[ $patch_name != */* && $patch_name == *.patch ]] || exit 2
  patch --batch --fuzz=0 -p1 < "/integration/patches/$patch_name"
done < /integration/patches/series
scripts/config --set-str LOCALVERSION '-heimdall' \
  --disable LOCALVERSION_AUTO --enable MODULE_SIG_FORCE \
  --set-str MODULE_SIG_KEY '/run/secrets/kernel_key'
make olddefconfig
# A build using a different certificate must not reuse a cached signed kernel.
openssl x509 -in /run/secrets/kernel_key -outform DER -out /tmp/module-cert.der
test "$(sha256sum /tmp/module-cert.der | cut -d ' ' -f 1)" = "$MODULE_CERT_SHA256"
mkdir -p /rootfs/certs
cp /tmp/module-cert.der /rootfs/certs/module-signing.der
openssl x509 -in /run/secrets/kernel_key -out /rootfs/certs/module-signing.pem
rm /tmp/module-cert.der
