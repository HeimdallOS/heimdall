<!-- SPDX-License-Identifier: Apache-2.0 -->
<!-- Copyright The HeimdallOS Authors. -->

# OpenSSF Best Practices submission worksheet

This worksheet records evidence for a maintainer's application. It is not a badge award or a claim that every criterion is met. Use the [current passing criteria](https://www.bestpractices.dev/en/criteria/0) when submitting the form. A maintainer must supply the answers about people and private vulnerability reports.

Project name: HeimdallOS. Website: https://heimdallos.github.io/. Source: https://github.com/HeimdallOS/heimdall. Implementation languages include Go, C, Python and shell. The operating system runs Kubernetes and preserves the Talos API and machine configuration format.

## Evidence available for the form

| Area | Proposed answer and evidence |
| --- | --- |
| Purpose and public source | Met: [README](../../README.md), public Git repository and intermediate commits reviewed through pull requests. |
| Contribution process | Met: [CONTRIBUTING.md](../../CONTRIBUTING.md) and [code style](code-style.md). |
| Licensing | Met: [LICENSING.md](../../LICENSING.md); inherited files retain MPL-2.0 and new HeimdallOS files use Apache-2.0. |
| Documentation | Met for basic and interface documentation: [site](https://heimdallos.github.io/docs/) and generated API/configuration references. |
| Releases | Unique tagged versions and release notes are published in [GitHub Releases](https://github.com/HeimdallOS/heimdall/releases). Review each release's notes for upgrade impact and fixed CVEs before answering the corresponding questions. |
| Bug reporting and discussion | Public [issues](https://github.com/HeimdallOS/heimdall/issues) and pull requests provide searchable discussions. Historical response rates still need a maintainer's check. |
| Private security reports | Process documented in [SECURITY.md](../../SECURITY.md). Confirm response-time evidence from private reports before answering. |
| Build and automated tests | Make targets and [release workflow](../../.github/workflows/heimdall-release.yaml); [release run](https://github.com/HeimdallOS/heimdall/actions/runs/48784642096) built and booted a QEMU cluster. |
| New-feature tests and lint | Policy in [AGENTS.md](../../AGENTS.md), code style and the lint workflow. Review recent feature PRs to establish adherence; policy alone is not evidence that every change follows it. |
| Delivery integrity | HTTPS release downloads, signed checksum manifests, keyless image and file signatures. Live verification evidence is on the [site](https://heimdallos.github.io/docs/how-to/verify-release-artifacts/). |
| Static analysis | govulncheck, osv-scanner and CodeQL in [security workflow](../../.github/workflows/heimdall-security.yaml). These checks are informational; do not infer vulnerability remediation from a green workflow. |

## Answers that remain unconfirmed

Leave these unknown until the maintainer has evidence: developer security expertise, response times and response rates, complete cryptographic defaults and key lengths, vulnerability remediation deadlines, credential exposure history, branch/test coverage, and the handling of all static-analysis findings. Do not select "not applicable" simply because the evidence has not been collected.

Review every criterion individually when transferring this worksheet to the form. Record the submitted project URL here after the maintainer submits it. The Scorecard badge in the README is a separate automated assessment and does not replace this application.
