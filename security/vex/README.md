<!-- SPDX-License-Identifier: Apache-2.0 -->
<!-- Copyright The HeimdallOS Authors. -->

# Maintained vulnerability assessments

`assessments.json` contains reviewed OpenVEX statements. A release copies these assessments into its own document without changing the product identifiers. Exact image digests prevent an assessment for an older image from exempting a replacement image.

A `not_affected` statement must identify the CVE and exact product, give an OpenVEX justification, and include an impact statement linking to evidence. A scanner disagreement or a version suffix alone is not enough. `under_investigation` does not suppress a release blocker. Review changes through a pull request; never add an exception merely to make a release pass.

The file holds 69 `not_affected` assessments for the Linux 7.3.8 kernel in the imager image. Scanners compare the kernel version `7.3.8-talos` with the first fixed version `7.3.8` and report it as older; the Linux CNA records for these CVEs mark 7.3.8 itself as unaffected, and `kernel-7.3.8-evidence.json` keeps the hashes of those records and of the reviewed kernel binaries. The release workflow extends these assessments to a newly built imager digest only when both kernel binaries in it match the reviewed hashes byte for byte; a different kernel gets no exemption and must be assessed again.

Every release publishes the resulting document as `release.openvex.json` among its files and attaches it to each image as a signed attestation.
