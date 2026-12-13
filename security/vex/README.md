<!-- SPDX-License-Identifier: Apache-2.0 -->
<!-- Copyright The HeimdallOS Authors. -->

# Maintained vulnerability assessments

`assessments.json` contains reviewed OpenVEX statements. A release copies these assessments into its own document without changing the product identifiers. Exact image digests prevent an assessment for an older image from exempting a replacement image.

A `not_affected` statement must identify the CVE and exact product, give an OpenVEX justification, and include an impact statement linking to evidence. A scanner disagreement or a version suffix alone is not enough. `under_investigation` does not suppress a release blocker. Review changes through a pull request; never add an exception merely to make a release pass.

The initial imager finding is still under investigation. No vulnerability has been declared `not_affected` by this file.
