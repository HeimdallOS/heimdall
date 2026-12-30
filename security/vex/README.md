<!-- SPDX-License-Identifier: Apache-2.0 -->
<!-- Copyright The HeimdallOS Authors. -->

# Maintained vulnerability assessments

`assessments.json` contains reviewed OpenVEX statements. A release copies these assessments into its own document without changing the product identifiers. Exact image digests prevent an assessment for an older image from exempting a replacement image.

A `not_affected` statement must identify the CVE and exact product, give an OpenVEX justification, and include an impact statement linking to evidence. A scanner disagreement or a version suffix alone is not enough. `under_investigation` does not suppress a release blocker. Review changes through a pull request; never add an exception merely to make a release pass.

The file holds `not_affected` assessments for the Linux kernel in the imager image: 69 for Linux 7.3.8 and 31 for Linux 7.3.10. Scanners compare a kernel version such as `7.3.10-talos` with the first fixed version `7.3.10` and report it as older; the Linux CNA records for these CVEs mark that version itself as unaffected. Each `kernel-<version>-evidence.json` keeps the hashes of those records and of the reviewed kernel binaries, and the result of checking the downstream kernel patches against the files each fix changes. The release workflow extends the assessments of one evidence file to a newly built imager digest only when both kernel binaries in it match that file's hashes byte for byte; a different kernel gets no exemption and must be assessed again.

Every release publishes the resulting document as `release.openvex.json` among its files and attaches it to each image as a signed attestation.
