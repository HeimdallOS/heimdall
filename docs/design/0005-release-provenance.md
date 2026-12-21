<!-- SPDX-License-Identifier: Apache-2.0 -->
<!-- Copyright The HeimdallOS Authors. -->

# Isolated release builds and provenance

Status: proposed implementation under coordinator direction, pending live validation.

The release caller invokes a reusable builder. It builds on a new GitHub-hosted
Ubuntu VM, uses no cross-run build cache, and requires the checked-out source SHA
to equal the caller workflow SHA. Arbitrary source-ref substitution is rejected.
The version and platform are explicit workflow inputs. GitHub provenance records
the workflow source commit, reusable builder and run invocation; it does not
embed the dispatch input values. Inspect the linked run for those values.

After build and integration tests, the builder stages images under candidate tags,
creates and verifies their signatures, per-platform SBOMs and maintained VEX, and
runs both vulnerability scanners. It generates GitHub artifact attestations for
all release files and image index digests before promotion. Verification requires
our reusable signer workflow, the exact source SHA, and a hosted runner. Every
verification failure prevents promotion and release creation.

The provenance bundle is attached separately: it cannot attest to itself. Its
signature is verified through GitHub's attestation verifier, not a checksum of
itself. Existing cosign signatures remain independently verifiable.

This follows GitHub's documented reusable-workflow model for SLSA Build Level 3:
https://docs.github.com/en/actions/how-tos/secure-your-work/use-artifact-attestations/increase-security-rating
A passing dry-run and verifier evidence are required before claiming this property
for a release. Old releases do not gain provenance retroactively. The kernel and
other package inputs remain upstream dependencies; this provenance establishes
our build origin, not their source reproducibility.

The fresh runner costs more build time than the persistent self-hosted cache.
That is intentional: a prior runner job must not influence the release filesystem.
No new credentials or long-lived signing keys are introduced. Production changes
are coordinated in SESSION_LOG with w3-release before merge.
