<!-- SPDX-License-Identifier: Apache-2.0 -->
<!-- Copyright The HeimdallOS Authors. -->

# Maintained vulnerability assessments

`assessments.json` contains reviewed OpenVEX statements. A release copies these assessments into its own document without changing the product identifiers. Exact image digests prevent an assessment for an older image from exempting a replacement image.

A `not_affected` statement must identify the CVE and exact product, give an OpenVEX justification, and include an impact statement linking to evidence. A scanner disagreement or a version suffix alone is not enough. `under_investigation` does not suppress a release blocker. Review changes through a pull request; never add an exception merely to make a release pass.

The file holds `not_affected` assessments for the Linux kernel in the imager image: 69 for Linux 7.3.8 and 31 for Linux 7.3.10. Scanners compare a kernel version such as `7.3.10-talos` with the first fixed version `7.3.10` and report it as older; the Linux CNA records for these CVEs mark that version itself as unaffected. Each `kernel-<version>-evidence.json` keeps the hashes of those records and of the reviewed kernel binaries, and the result of checking the downstream kernel patches against the files each fix changes. The release workflow extends the assessments of one evidence file to a newly built imager digest only when both kernel binaries in it match that file's hashes byte for byte; a different kernel gets no exemption and must be assessed again.

`openssl-4.1.1-evidence.json` supports a different kind of assessment: CVE-2026-120664 in OpenSSL 4.1.1 is in X.509 path validation, and no program in the root filesystem can reach it. The file lists every file of the reviewed root filesystem that links libcrypto or libssl, with its hash and the symbols it imports; none imports `X509_verify_cert` or another entry point into path validation, and libssl is not shipped. Grype applies VEX to the root filesystem SBOM only through its source, `pkg:generic/heimdallos` and the build version, not an image digest. The catalog therefore holds no such statement: the release workflow lists the same files of the build it is releasing, and only when that list is identical for every architecture does `release-vex.py` add the statement, naming that build version. When OpenSSL or any of the listed files changes, the assessment no longer applies.

Every release publishes the resulting document as `release.openvex.json` among its files and attaches it to each image as a signed attestation.
