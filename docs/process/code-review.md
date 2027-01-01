<!-- SPDX-License-Identifier: Apache-2.0 -->

# Code review

Every change to HeimdallOS is reviewed before it reaches main, and most changes are now written by AI agents.
This page says what a reviewer checks, in which order, what evidence a pull request must carry, which changes need an agreed design first, and how agent reviewers and maintainers share the work.
How the code itself should look is in [code-style.md](code-style.md); this page links to it instead of repeating it.

The rules come from evidence, not taste.
We read the review processes of Kairos, Go, Kubernetes, the Linux kernel, etcd, containerd, Cilium, PostgreSQL, Rust, Chromium and Google's engineering practices, and we sampled 1,986 pull requests that Kairos, Kubernetes, Cilium, etcd, containerd and Talos merged or closed between June 2025 and December 2026, then classified why reviewers asked for changes and why pull requests were closed.
The method, the counts and the examples are in [code-review-evidence.md](code-review-evidence.md).

## What the evidence says

Six findings shaped the rules below.

1. Reviewers object to the design more often than to anything else. Design was the subject of feedback on 32% of the pull requests that got substantive review, and it was the stated reason for 105 of 880 closed pull requests. In Talos alone, 29 pull requests were closed because the maintainers did not want the approach. A design agreed before the code is written saves both sides that round.
2. Correctness comes second (27%), readability third (22%) and missing or weak tests fourth (16%). These are the bulk of a normal review.
3. Most closed pull requests were never rejected on their merits. A fifth were duplicates or superseded by another pull request, often because several people or agents worked on the same issue, and another third were abandoned or withdrawn. More than a quarter of closures carry no stated reason at all.
4. Merged pull requests are small. The median merged change is 29 lines in etcd, 47 in containerd and Cilium, 58 in Kairos, 74 in Kubernetes and 109 in Talos. Reviewers rarely say "too big"; large pull requests wait or are closed without that word.
5. Pull requests with signs of AI authorship are over-represented among the closed ones in every project, for example 23 closed against 1 merged in the etcd sample and 31 against 15 in Kubernetes. The reasons are specific: invented fields and APIs, tests that test nothing, fixes for problems nobody has seen, misread issues, batches of pull requests opened at once, and authors who cannot explain the change.
6. Where agents write and review openly, as in Kairos, agent reviewers find real defects: a password sent in a URL, a test that never reached the code it claimed to cover, a context that leaked a server. Their findings are useful because they come with a reproduction, and a maintainer still decides.

## Who reviews

Every pull request gets two kinds of review.

**An agent reviewer** follows the [`code-review` skill](https://github.com/HeimdallOS/skills/blob/main/skills/code-review/SKILL.md) on every pull request that is ready for review.
It runs in a fresh session and, where possible, uses a different model from the one that wrote the change, because a model tends to accept its own output ([Rust LLM review guidance](https://rustc-dev-guide.rust-lang.org/llm-guidance/reviewing.html)).
It checks out the branch, runs the tests that cover the change, reproduces what the description claims, and posts one review with findings, each with a severity and evidence.
It posts its review as a comment: it never approves, never requests changes through the GitHub review state, never merges and never reviews a pull request that its own session wrote.

**A maintainer** reads the change and the agent's findings and makes the decision.
The maintainer owns the questions that an agent cannot settle: whether the project wants the change, whether the design fits, whether a compatibility or security trade-off is acceptable.
At least one maintainer who did not author the change approves it before it is merged.
A change to the API, the machine configuration, boot, installation, upgrade or a security boundary needs that approval from a maintainer even when the author is a maintainer, so that no one merges such a change alone.

This split follows what the projects we studied converged on: agents and linters take the mechanical and reproducible checks, and people keep the judgement ([Kubernetes AI guidance](https://github.com/kubernetes/community/blob/master/contributors/guide/contributing.md#ai-guidance), [kernel guidelines for tool-generated content](https://docs.kernel.org/process/generated-content.html), [Kairos QA skill](https://github.com/kairos-io/skills/blob/main/performing-kairos-qa/SKILL.md)).

## Before review: what the author brings

A reviewer starts only when the pull request carries the evidence below.
If something is missing, the first finding says so, and the review stops there.

- **A problem that exists.** The description links an issue that states the problem. A bug fix shows the failure before the fix: a test that fails without the change, a log, or a recording. A performance change shows measurements before and after. Several rejected pull requests in our sample fixed problems that nobody had seen, or rested on a premise that the maintainer showed to be wrong.
- **No duplicate work.** Before starting, the author searched for open pull requests that reference the issue and said on the issue that they are working on it. When two pull requests address the same issue, a maintainer picks one within two working days and closes the other with a link.
- **Tests.** Every change in behaviour comes with a test that fails without it. The test checks the behaviour, not that the code was called; a test that cannot fail is not a test. The author ran the tests locally and put the output into the description, or says what could not be run.
- **A live run where unit tests cannot prove the change.** A change to boot, installation or upgrade has an `e2e-qemu` run linked in the pull request. A change that a user sees on the command line or in the API comes with a terminal recording of the real command on a test cluster (`asciinema rec`), as the [test strategy](../testing/strategy.md) describes.
- **A design, when one is required.** See the next section.
- **Disclosure.** The description says which AI tool and which exact model wrote the change, and whether a person read the code, as [AI_POLICY.md](../../AI_POLICY.md) requires. A named person answers for the change and for the replies to review.
- **Green mechanical checks.** Sign-off, license headers, the title format and the linters are checked by CI. A reviewer points to a failing check instead of repeating it.

## Design first

Design disagreement is the most common reason for rejection, so changes that are expensive to undo start with a design document in `docs/design/`, written with the [`writing-a-design-doc` skill](https://github.com/HeimdallOS/skills/blob/main/skills/writing-a-design-doc/SKILL.md).
The implementation pull request is opened after the maintainers accept the design, links it, and lists every place where the code differs from it.
Kubernetes runs the same rule for its API ([API review process](https://github.com/kubernetes/community/blob/master/sig-architecture/api-review-process.md)), and Go does for language and library changes ([contribution guide](https://go.dev/doc/contribute)).

A design is required for:

- a new or changed RPC, message or field in the node API under `api/`;
- a new machine configuration document or field, or a change to how an existing one is validated or applied;
- a new `talosctl` command or a change in what an existing command does;
- a change to the boot, installation, upgrade or reset sequence;
- a new service in the base system, or the removal or replacement of a component inherited from Talos;
- a change to authentication, authorization, certificates or another security boundary.

A pull request in one of these areas without an accepted design gets one blocking finding, and the reviewer does not review the code until the design is agreed.

## Compatibility with Talos

HeimdallOS promises that clusters, tools and configurations made for Talos keep working.
A reviewer treats every break of that promise as a blocker unless an accepted design allows it.

- **Node API.** Fields and RPCs are not removed, renumbered or retyped, and an existing field keeps its meaning. A new field is optional, and its zero value means the old behaviour. The `buf breaking` check in `api/buf.yaml` catches the mechanical part; the reviewer checks the meaning.
- **Machine configuration.** A configuration that Talos of the same version accepts is accepted by HeimdallOS and has the same effect. A new setting is optional, and a default does not change for configurations that already exist. Validation does not start to reject a configuration that was accepted before; a setting is first deprecated with a warning for at least one minor release.
- **Upgrades.** A node upgrades from the previous HeimdallOS minor release and from the Talos release we track, and rolls back. A change to upgrade, to on-disk state or to the format of stored resources needs the `e2e-qemu` run that covers upgrade.
- **Clients.** `talosctl` of the same version and the tools listed in the [test strategy](../testing/strategy.md#compatibility) keep working.

## The reviewer checklist

The checklist is ordered by how often each problem caused change requests and rejections in the projects we studied, with two exceptions: compatibility and security are rare but always block, so they are checked early.
The agent skill uses the same order.

1. **Purpose and design.** The change solves the problem in the linked issue, in the way the issue or the accepted design agreed. It does not fix a symptom where the cause is elsewhere: in the kernel, in a library, in the user's tooling. It does not do what the issue author suggested when a maintainer has already said otherwise.
2. **Compatibility.** The rules above.
3. **Correctness.** The code does what the description says, including error paths, concurrency, a node that reboots halfway, an empty or removed configuration document, and every edge case the change touches. Every claim in the description is reproduced, not believed.
4. **Security.** Inputs from the network and from configuration are untrusted. Secrets do not appear in URLs, logs or error messages. Permissions are as narrow as the task needs. A workflow does not run untrusted code with access to secrets.
5. **Tests.** A test fails without the change and passes with it. It checks results, not calls, and does not sleep to wait. A new test belongs next to the existing tests of the same behaviour, not in a near copy of them.
6. **Readability.** The change follows [code-style.md](code-style.md). The reviewer cites the rule there instead of restating it.
7. **Scope and size.** The pull request does one thing. A bug fix is not mixed with a refactoring, because the fix may need a backport and the refactoring should not come with it ([Cilium review process](https://docs.cilium.io/en/latest/contributing/development/reviewers_committers/review_process/)). Dependency updates, formatting of untouched code and drive-by renames go to their own pull requests.
8. **Documentation.** A change that users see, such as a new feature, a fixed behaviour, a new flag or a new error message, comes with documentation on the website in the same set of pull requests, written from a live run with a terminal recording. Without it, the change is not done and is not merged. Error messages and command output say what happened and what to do.
9. **Process.** The description, the issue link, the disclosure and the release note are present and accurate.
10. **Licensing and names.** Files from Talos keep their MPL-2.0 notice, and MPL code does not move into new Apache-2.0 files, as [LICENSING.md](../../LICENSING.md) explains. Nothing is copied or paraphrased from projects under the Business Source License or from the Talos documentation, and nothing new is named "Talos".

### Signs of an unreviewed AI change

The reviewer also looks for the failures that made maintainers close AI-written pull requests in our sample.
Each of these is a blocking finding:

- a field, type, flag, function or command that does not exist in the code or in the dependency version in `go.mod`;
- a test that cannot fail, that tests the standard library or itself, or that asserts nothing;
- a fix for a problem with no reproduction, or a premise that the code contradicts;
- a change that solves a different problem from the one in the issue;
- comments that narrate the code or argue with a claim nobody made, instead of explaining why;
- a description or a reply to review that does not match what the code does.

When the author cannot explain a part of the change in their own words, the reviewer asks once.
If the answer does not come or does not match the code, the maintainer closes the pull request and says why.

## Size

A pull request that a reviewer can read in one sitting gets a better review.

- Aim for at most 400 changed lines of hand-written code. Generated code, such as protobuf output and reference documentation, does not count, but it goes in a separate commit.
- Above 800 hand-written lines, the description explains why the change cannot be split. Without that explanation, the reviewer asks for a split before reviewing.
- A large feature lands as a series of pull requests that each build, pass the tests and leave main releasable, following the accepted design. The kernel asks for the same with patch series ([submitting patches](https://docs.kernel.org/process/submitting-patches.html#separate-your-changes)), and [Google's guide](https://google.github.io/eng-practices/review/developer/small-cls.html) calls 100 lines a reasonable change and 1,000 usually too large.

## Severity and what blocks a merge

Every finding has one of four severities.

| Severity | Meaning | Merge |
|---|---|---|
| Blocker | A bug, a compatibility or security break, a missing test for a behaviour change, missing required evidence (design, live run, reproduction), a license problem, or a sign of an unreviewed AI change | Blocked until fixed |
| Major | A real problem that does not break users today: a missing error path, a misleading name in an exported API, documentation that will be wrong | Fixed in this pull request, or the maintainer records in the review why it can wait and links a follow-up issue |
| Minor | Readability or structure that makes the code harder to maintain | The author fixes it or explains why not |
| Nit | A matter of taste | The author decides; it never blocks |

A pull request is merged when no blocker is open, every major finding is fixed or waived in writing, the required checks are green, and a maintainer has approved the latest commit.
A new push after approval needs a new approval, as in the Kairos ruleset, so that what was approved is what is merged.

## Timing

Long waits lose contributors and leave work to go stale; in our sample, 17% of closed pull requests were abandoned.

- The agent review runs within a day of the pull request becoming ready for review.
- A maintainer responds within two working days: with a review, a question, or a note saying when they will review. [Google's guide](https://google.github.io/eng-practices/review/reviewer/speed.html) sets one working day; [Chromium](https://chromium.googlesource.com/chromium/src/+/main/docs/code_reviews.md) asks authors to add another reviewer after two.
- The tracker bot marks a pull request without activity for 30 days as stale, as [development-process.md](../development-process.md#the-tracker-bot) describes.
- Whoever closes a pull request says why, in one sentence, and links the pull request or issue that replaces it.

## Disagreements

The author answers every finding: with a fix, or with a reason why the finding is wrong.
An agent's finding is dismissed with a one-line reason, and the maintainer decides whether the reason holds.
When an author and a reviewer still disagree after two rounds, the question moves out of the code: into the issue, a design document or the community meeting.
The maintainers then decide by lazy consensus, and by a vote if a maintainer objects, as [GOVERNANCE.md](../../GOVERNANCE.md#how-decisions-are-made) describes.

## Sources

- Kairos: [AGENTS.md](https://github.com/kairos-io/kairos/blob/master/AGENTS.md), [CONTRIBUTING.md](https://github.com/kairos-io/kairos/blob/master/CONTRIBUTING.md), [governance](https://github.com/kairos-io/community/blob/main/GOVERNANCE.md), [branch ruleset](https://github.com/kairos-io/kairos/blob/master/.github/rulesets/main.json), [QA skill](https://github.com/kairos-io/skills/blob/main/performing-kairos-qa/SKILL.md)
- Go: [contribution guide](https://go.dev/doc/contribute), [Go Code Review Comments](https://go.dev/wiki/CodeReviewComments)
- Kubernetes: [pull requests](https://github.com/kubernetes/community/blob/master/contributors/guide/pull-requests.md), [review guidelines](https://github.com/kubernetes/community/blob/master/contributors/guide/review-guidelines.md), [OWNERS](https://github.com/kubernetes/community/blob/master/contributors/guide/owners.md), [API review process](https://github.com/kubernetes/community/blob/master/sig-architecture/api-review-process.md), [AI guidance](https://github.com/kubernetes/community/blob/master/contributors/guide/contributing.md#ai-guidance)
- Linux kernel: [submitting patches](https://docs.kernel.org/process/submitting-patches.html), [netdev maintainer handbook](https://docs.kernel.org/process/maintainer-netdev.html), [tool-generated content](https://docs.kernel.org/process/generated-content.html), [AI coding assistants](https://docs.kernel.org/process/coding-assistants.html)
- etcd: [CONTRIBUTING.md](https://github.com/etcd-io/etcd/blob/main/CONTRIBUTING.md)
- containerd: [project contributing guide](https://github.com/containerd/project/blob/main/CONTRIBUTING.md), [repository contributing guide](https://github.com/containerd/containerd/blob/main/CONTRIBUTING.md), [AGENTS.md](https://github.com/containerd/containerd/blob/main/AGENTS.md)
- Cilium: [review process](https://docs.cilium.io/en/latest/contributing/development/reviewers_committers/review_process/), [AI policy](https://github.com/cilium/community/blob/main/AI-POLICY.md), [AGENTS.md](https://github.com/cilium/cilium/blob/main/AGENTS.md)
- PostgreSQL: [reviewing a patch](https://wiki.postgresql.org/wiki/Reviewing_a_Patch), [CommitFest](https://commitfest.postgresql.org/)
- Rust: [LLM usage policy](https://forge.rust-lang.org/policies/llm-usage.html), [reviewing with LLMs](https://rustc-dev-guide.rust-lang.org/llm-guidance/reviewing.html), [contributing](https://rustc-dev-guide.rust-lang.org/contributing.html)
- Chromium: [code reviews](https://chromium.googlesource.com/chromium/src/+/main/docs/code_reviews.md)
- Google: [engineering practices](https://google.github.io/eng-practices/review/)
- Talos: [AI policy](https://github.com/siderolabs/talos/blob/main/AI_POLICY.md)
