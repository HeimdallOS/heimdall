<!-- SPDX-License-Identifier: Apache-2.0 -->
<!-- Copyright The HeimdallOS Authors. -->

# Kernel module signing key

HeimdallOS needs its own module signing identity so it can ship out-of-tree
modules and support additional boards. Only the kernel changes provenance;
userspace packages continue to come from `siderolabs/pkgs`. The existing
`PKG_KERNEL` build variable selects a candidate. The release default stays
upstream until QEMU, scenarios, and the security stand pass on that candidate.

Status: proposed provisioning procedure. No persistent key or public release
certificate has been provisioned. This document does not claim a hardware boot
or a completed kernel release. Tracking: HeimdallOS/heimdall#113.

## Custody

Use an RSA-4096 private key and its X.509 certificate in one PEM bundle, held as
the GitHub environment secret `KERNEL_MODULE_SIGNING_PEM` in a protected
`kernel-signing` environment. Restrict deployment branches to reviewed main
and release tags and require a maintainer approval for access. Repository-wide
secrets would expose the key to any workflow with access to them; use the
protected environment instead. Keep an encrypted offline recovery copy with
access limited to the maintainers. The agent must never create the secret.

Mount the bundle with a BuildKit secret for compilation and module installation.
Never pass it through a build argument, copy it into a build context, print it,
or upload it as an artifact. Do not export a private intermediate build stage.
Destroy the job's temporary key directory in an `always()` cleanup step.
BuildKit does not include secret contents in cache keys: pass the SHA-256 of the
public certificate as a build argument and check it in the signing step so a
rotation invalidates cached output.

Cosign authenticates an OCI image or release artifact through GitHub OIDC. It
is a separate identity from the X.509 key the kernel uses to accept modules.
A cosign signature does not make a module loadable.

## Maintainer provisioning

1. Generate the RSA-4096 key and a self-signed X.509 certificate on a trusted
   offline machine. Use a distinct subject, serial, and a documented expiry.
   Record the custodian, creation date, expiry, and SHA-256 certificate fingerprint.
2. Open a PR containing only the public PEM certificate at
   `kernel/certs/module-signing.pem`. Have a second maintainer compare its
   fingerprint over a separate channel. Inspect the file for private-key blocks.
3. Configure the protected environment and store the combined private key and
   certificate bundle as `KERNEL_MODULE_SIGNING_PEM`. Do not attach it to an issue,
   PR, chat, or terminal recording. Keep any unencrypted temporary copy outside
   the checkout and remove it after provisioning.
4. Run the candidate build from reviewed main. Require exact equality between
   the committed public certificate and the certificate extracted from the
   secret. A configured but invalid or mismatched secret must fail the build;
   it must never silently fall back to an ephemeral identity.
5. Check that the built kernel trusts that certificate, loads the approved
   signed test module, and rejects unsigned and differently signed copies.
   Inspect every published filesystem and archive for private-key material.
6. Publish the public PEM and DER certificates, their checksums and fingerprint
   with the release assets. Include the certificate fingerprint, source commit,
   kernel configuration, patch list, toolchain digests, and kernel package digest
   in build evidence. Release workflow integration belongs to w3-release.

## Builds before provisioning

`hack/heimdall/kernel/signing-key.sh` creates a temporary RSA-4096 key when the
secret is absent. It writes an explicit notice and job summary. It validates a
provided bundle, including key/certificate agreement and at least one day of
certificate validity. The public outputs are `certificate.pem` and
`certificate.der`; `signing.pem` is private. The output directory must not
already exist and must be outside the build context.

Use the same temporary key for two clean builds and their example extension.
Different runs have different keys and cannot be compared byte for byte or
share modules. An ephemeral candidate must not become the release default.
Destroy the key at the end of the job; retain only the public certificate and
evidence. Never publish a temporary private key to let later extensions reuse it.

## Extension builders

A public certificate verifies a signature; it cannot create one. External
builders submit reproducible source and the exact target kernel package digest
for review. An approved build runs in the protected signing environment and
signs stripped modules with that kernel's `scripts/sign-file`. Only approved
source may execute in a job with the private key: arbitrary third-party build
scripts in that job could steal it. A separate signing job should accept only
reviewed module artifacts whose digest and provenance it verifies.

Record the kernel release, architecture, configuration and `Module.symvers`
digest. Compile against the matching kernel build tree, strip before signing,
and compress only after signing. Package the signed modules as a system
extension, regenerate dependency metadata in the assembled root filesystem,
and test loading on that kernel. Signing alone does not establish ABI compatibility.

## Rotation and compromise

For a planned rotation, enroll the new public certificate in a transition kernel
alongside the old one, while continuing to sign with the old key. Boot and test
the transition kernel, then rebuild extensions with the new key. Publish a table
of kernel digests, accepted certificate fingerprints, and compatible extension
digests. Once all supported upgrades have a tested path, remove the old public
certificate in a later kernel and retire the old secret. Keep public certificates
and historical release evidence available.

If the private key is compromised, revoke access to the signing environment,
stop publishing, and generate a replacement with a maintainer. A new kernel
must remove the compromised certificate and extensions must be rebuilt and
signed again. An already booted kernel still trusts its embedded key; deleting
a GitHub secret or revoking cosign credentials does not revoke that trust.
Document that an old installer or rollback can reintroduce the compromised key.

## KMS alternative

A PKCS#11-backed HSM can keep the private key non-exportable. Adopt it only after
testing the kernel's OpenSSL tooling and `scripts/sign-file` against the chosen
provider, including authentication, outages, audit logs, and rotation. A generic
cloud KMS signing endpoint is not a drop-in PEM key or PKCS#11 provider. Do not
claim KMS support until that integration has a live test. The protected GitHub
secret is the initial proposed mechanism.

## Reproducibility and acceptance

Pin source commits and checksums, toolchain image digests, build paths, locale,
`SOURCE_DATE_EPOCH`, `KBUILD_BUILD_TIMESTAMP`, `KBUILD_BUILD_USER`,
`KBUILD_BUILD_HOST`, and `KBUILD_BUILD_VERSION`. Both clean builds use the same
certificate and key. Compare the kernel and installed module contents, including
signatures; record differences as failures. Record the limits of this comparison:
a third party without the private key needs published detached module signatures
or unsigned intermediate artifacts to reproduce signed outputs independently.

The implementation must pass positive loading, unsigned rejection, wrong-key
rejection, extension compatibility, and key-rotation tests before persistent
signing is considered ready for release. The relevant Linux references are
[module signing](https://docs.kernel.org/admin-guide/module-signing.html) and
[reproducible builds](https://docs.kernel.org/kbuild/reproducible-builds.html).
