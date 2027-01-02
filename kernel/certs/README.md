<!-- SPDX-License-Identifier: Apache-2.0 -->
<!-- Copyright The HeimdallOS Authors. -->

# Module signing certificates

No persistent certificate is enrolled yet. A maintainer must commit the public
certificate as `module-signing.pem` before enabling persistent signing. Never
commit a private key. See [the signing procedure](../../docs/process/kernel-signing-key.md).

Ephemeral certificates belong to the artifacts of their own build; they do not
establish a release signing identity.
