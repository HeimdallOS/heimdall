<!-- SPDX-License-Identifier: Apache-2.0 -->
<!-- Copyright The HeimdallOS Authors. -->

# FIPS userspace release variant

Status: proposed; no FIPS release artefact or boot verification has been produced.

HeimdallOS already passes `GOFIPS140` from the Makefile into the Go build stage,
but the default is `off`. The existing `unit-tests-fips` target uses `latest`
and `GODEBUG=fips140=only`. That target tests packages; it does not demonstrate
that a published node image runs in FIPS mode.

## Build and verification boundary

The optional variant must cover the Go userspace services shipped in the node
image, including machined, apid and trustd, and its matching CLI. Keep its image
tags and artefact names separate from the ordinary release. Record the Go
version, exact module selection, build settings and image digests in the result.
Select a frozen module supported by the pinned Go toolchain; do not treat the
moving `latest` selection as evidence of a validated module.

The native Go module is described in the
[Go FIPS documentation](https://go.dev/doc/security/fips140). Module selection,
runtime activation and applicability of the module's validated operating
environments must all be checked. These checks cover the Go module, not every cryptographic operation in the OS.

## Remaining implementation

1. Inventory all userspace Go build stages and check that each consumes the
   selected `GOFIPS140` value. Include components built outside this repository
   in the inventory and mark them as gaps until tested.
2. Add an optional release input and isolated build output directory. Publish
   a separate installer/imager and matching binaries only after their tests pass.
   Coordinate these edits with the release and supply-chain owners.
3. Set and test the runtime FIPS policy for each service. The existing
   `pkg/machinery/fipsmode` helpers expose native module state; audit every call
   to `SkipEnforcement` before promising that all operations use approved crypto.
4. Boot the variant on a runner. Record the node's security-state resource and
   assert its FIPS state. `getFIPSState` in the runtime security-state controller
   describes the machined process; it cannot establish the state of apid,
   trustd or other binaries. Add service-specific evidence for those processes.
5. Exercise API authentication, certificate issuance and rotation, discovery,
   Kubernetes bootstrap and upgrade using the variant. Preserve the logs and
   a terminal recording. A build flag or a host-side probe alone is insufficient.
6. Import the run through the site's `scripts/import-run.py` and document the
   exact tested boundary, module version and remaining exclusions. Until then,
   report FIPS as `not-run`, never `passed`.

## Acceptance

A release may list the optional variant only when the image was booted, each
in-scope binary reported enabled FIPS mode, and the functional checks passed.
Failure must withhold the optional artefacts without changing the meaning of
an ordinary release. This proposal does not establish that the OS meets FIPS 140-3 requirements.
