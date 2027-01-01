## What does this change?

## Why is it needed?

## Issue

Fixes HeimdallOS/heimdall#  <!-- or: Part of HeimdallOS/heimdall# -->

## AI use

<!-- See AI_POLICY.md. If you did not use AI, write "None" and delete the list. -->

- Written with: <!-- the tool and the exact model, for example Kiro with Claude Opus 5.5 -->
- Read by a person before opening: <!-- yes or no -->
- Reviewed with: <!-- another model, what it found and what you did about it, or "not reviewed" -->

## Test results

<!-- Run the tests locally and paste the output, or the summary and the failures if it is long. Remove tokens, addresses and host names. Say what you could not run. -->

<details>
<summary>Output of make lint and make unit-tests</summary>

```text

```

</details>

## QA

<!--
A person or an agent who tests this change posts the verdict as a separate comment, not here:

### QA Result: PASS

followed by the build or commit tested, the steps, and links to the terminal recording and logs.
Use FAIL when the change does not work and BLOCKED when it could not be tested, and say why.
The qa-verdicts workflow turns the latest verdict into a "qa: ..." label and the "QA verdicts" check.
-->

What should a tester try, and on what kind of cluster?

## Checklist

- [ ] Every commit is signed off (`git commit --signoff`).
- [ ] New source files have the `SPDX-License-Identifier: Apache-2.0` header, and changed MPL-2.0 files keep their notice (see `LICENSING.md`).
- [ ] If this pull request replaces an MPL-2.0 file, it links the behaviour description, and the implementer did not use the original code.
- [ ] The title is a Conventional Commit subject, such as `fix(network): ...`.
- [ ] I added or updated tests.
- [ ] `make lint` and `make unit-tests` pass locally, and the output is above. If I could not run all of it, I said what is missing.
- [ ] Go code only: `hack/heimdall/lint-heimdall.sh` passes, and a maintainer, or an agent in the maintainer role, reviewed the change against `docs/process/code-style.md`.
