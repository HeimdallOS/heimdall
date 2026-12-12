<!-- SPDX-License-Identifier: Apache-2.0 -->

# Code review: the evidence

This page is the research behind [code-review.md](code-review.md).
It records how eleven projects describe their review process, how we sampled and classified pull requests from six of them, the counts, and the examples we drew the rules from.

## How the projects review

The table compares what each project writes down about review.
"Approval" is what a change needs before it is merged; "time" is the response time the project asks for, where it names one.

| Project | Who reviews and approves | Size and splitting | Evidence asked for | Disagreements | Time | AI-written changes |
|---|---|---|---|---|---|---|
| [Kairos](https://github.com/kairos-io/kairos/blob/master/CONTRIBUTING.md) | One approval from a code owner; a push after approval needs a new one; the `QA: pass` label is a required check ([ruleset](https://github.com/kairos-io/kairos/blob/master/.github/rulesets/main.json), [qa-gate](https://github.com/kairos-io/kairos/blob/master/.github/workflows/qa-gate.yaml)) | Small, single-purpose pull requests; no stacking on unmerged branches ([AGENTS.md](https://github.com/kairos-io/kairos/blob/master/AGENTS.md)) | A test for every change; a boot for a boot-path change; QA reaches the change the way a user does ([QA skill](https://github.com/kairos-io/skills/blob/main/performing-kairos-qa/SKILL.md)) | Lazy consensus, then a GitVote vote ([governance](https://github.com/kairos-io/community/blob/main/GOVERNANCE.md)) | Not stated | Allowed with disclosure; agents author, review and run QA under named accounts |
| [Go](https://go.dev/doc/contribute) | A maintainer's Code-Review +2, no Hold, and two Google employees involved as author or reviewer | One commit per change; an issue for anything non-trivial; proposals for language and library changes | `all.bash` passes; trybots on several platforms | The proposal process | Triage within a few days | Not stated |
| [Kubernetes](https://github.com/kubernetes/community/blob/master/contributors/guide/pull-requests.md) | `/lgtm` from a reviewer and `/approve` from an approver in OWNERS ([OWNERS](https://github.com/kubernetes/community/blob/master/contributors/guide/owners.md)); API changes need an API reviewer ([API review](https://github.com/kubernetes/community/blob/master/sig-architecture/api-review-process.md)) | "100 small, obvious pull requests" over "10 unreviewable monoliths"; KEP for features | Tests; release note | Architectural changes settled before nits ([review guidelines](https://github.com/kubernetes/community/blob/master/contributors/guide/review-guidelines.md)); SIGs decide | Pull requests older than 90 days are closed | Disclosure required; no large AI-generated pull requests; the author must explain the change and answer review personally ([AI guidance](https://github.com/kubernetes/community/blob/master/contributors/guide/contributing.md#ai-guidance)) |
| [Linux kernel](https://docs.kernel.org/process/submitting-patches.html) | Subsystem maintainers; `Reviewed-by` and `Tested-by` tags | One logical change per patch; netdev caps a series at 15 patches ([netdev](https://docs.kernel.org/process/maintainer-netdev.html)) | Builds without warnings, `checkpatch.pl`, a reproducer for a bug fix | The maintainer decides | Resend after two to three weeks of silence; netdev triages within 48 hours | Disclose tools and prompts; agents must not add `Signed-off-by`; unverified reports and fixes waste maintainers' time ([tool-generated content](https://docs.kernel.org/process/generated-content.html), [coding assistants](https://docs.kernel.org/process/coding-assistants.html)); netdev runs LLM review bots and expects authors to answer them |
| [etcd](https://github.com/etcd-io/etcd/blob/main/CONTRIBUTING.md) | `/lgtm` and `/approve` from OWNERS through prow | Not stated | A unit test for every change; e2e or integration tests for features | Maintainers | Not stated | Reviewers link the Kubernetes AI guidance |
| [containerd](https://github.com/containerd/project/blob/main/CONTRIBUTING.md) | Two LGTMs from committers | Well-scoped pull requests without churn | Tests at the right level; `make check`; backward compatibility verified | Maintainers | Not stated | Allowed; the human reviews everything first, writes review replies personally, and needs approval to automate pull requests ([coding agent usage](https://github.com/containerd/project/blob/main/CONTRIBUTING.md#coding-agent-usage)) |
| [Cilium](https://docs.cilium.io/en/latest/contributing/development/reviewers_committers/review_process/) | Every CODEOWNERS team approves; committers merge | Bug fixes are not mixed with refactoring, because of backports | CI on all required workflows; release note; `upgrade-impact` label | Explicit approve or request changes; open questions go to Slack or the weekly meeting | Not stated | Disclosure with an "AI influence level"; no generated replies or descriptions; automated submissions closed ([AI policy](https://github.com/cilium/community/blob/main/AI-POLICY.md), [AGENTS.md](https://github.com/cilium/cilium/blob/main/AGENTS.md)) |
| [PostgreSQL](https://wiki.postgresql.org/wiki/Reviewing_a_Patch) | Reviewers sign up in the CommitFest; a committer commits | Not stated | Reviewer stages: submission, usability, feature test, performance, coding, architecture | Discussion on pgsql-hackers | First review within about five days | Not stated in the reviewer guide |
| [Rust](https://rustc-dev-guide.rust-lang.org/contributing.html) | A reviewer with r+ rights approves; bors merges | Small, targeted changes | Tests in the compiler test suite | Teams decide | Not stated | LLMs may analyse and review but not create diagnostics, docs or soundness-critical code; LLM review is advisory and must not be the only reviewer ([policy](https://forge.rust-lang.org/policies/llm-usage.html), [reviewing with LLMs](https://rustc-dev-guide.rust-lang.org/llm-guidance/reviewing.html)) |
| [Chromium](https://chromium.googlesource.com/chromium/src/+/main/docs/code_reviews.md) | OWNERS approve; two committers for a non-committer's change | Not stated | Not stated | Owners decide | Three review iterations a day; add a reviewer after two silent working days | Not stated |
| [Google](https://google.github.io/eng-practices/review/) | One reviewer with ownership and readability | About 100 lines is reasonable, 1,000 usually too large ([small CLs](https://google.github.io/eng-practices/review/developer/small-cls.html)) | Tests in the same change | Approve when the change improves code health, not when it is perfect ([standard](https://google.github.io/eng-practices/review/reviewer/standard.html)) | One working day at most ([speed](https://google.github.io/eng-practices/review/reviewer/speed.html)) | Not stated |
| [Talos](https://github.com/siderolabs/talos/blob/main/CONTRIBUTING.md) | Sidero maintainers | Not stated | `make conformance` | Maintainers | Not stated | Not accepted: every part must be written by the contributor, and a suspected AI contribution may be closed without explanation ([AI policy](https://github.com/siderolabs/talos/blob/main/AI_POLICY.md)) |

Three things are common to nearly all of them.
The author is responsible for the change and must be able to explain it.
Approval comes from someone who owns the code, not from anyone who looked at it.
Large or contested changes are settled in a design or proposal before the code is reviewed.

## Method

We sampled pull requests with the GitHub GraphQL API.
The period, from 11 June 2025 to 10 December 2026, was cut into six windows of three months, and from each window we took the 25 most recently created merged pull requests and the 25 most recently created pull requests that were closed without merging.
Pull requests from Dependabot, Renovate, GitHub Actions and the Kubernetes cherry-pick robot were excluded.
For Kairos the sample covers three repositories, `kairos-io/kairos`, `kairos-io/kairos-agent` and `kairos-io/AuroraBoot`, because the main repository alone had too few closed pull requests.
For every pull request we fetched the size, the labels, the description, up to 40 reviews with up to 8 inline comments each, and the last 15 conversation comments.

We then removed bot comments and prow commands, and dropped merged pull requests whose human feedback was only approval, thanks or a request to rebase.
That left 791 pull requests with substantive feedback and 880 closed pull requests to classify.
Each pull request was read and labelled by an AI agent with a fixed taxonomy and no keyword rules; one agent worked on each project.
We checked a random sample of the labels by hand against the review text.
An "AI signal" means that the description disclosed an AI tool, the author was a bot or a declared agent, or reviewers said that the change was AI-generated.

A pull request can have several feedback reasons but has one closure reason.
The labels rest on the text of the review; conversations held on Slack, in meetings or in linked issues are not in the data, which is why many closures are "unknown".

### Taxonomy

| Code | What reviewers objected to |
|---|---|
| `design` | The approach was not agreed, the maintainers did not want the feature, or a design, issue or KEP was needed first |
| `correctness` | A bug, a race, wrong behaviour or an unhandled edge case |
| `readability` | Naming, structure, simplification, comments, idiom beyond the linters |
| `tests` | Missing, weak or wrong tests; "how was this tested?" |
| `process` | Sign-off, commit message, template, issue link, AI disclosure |
| `docs` | User documentation, release note content, missing or wrong code comments |
| `compat` | API, configuration, flag or behaviour compatibility, upgrade and downgrade, deprecation |
| `security` | Permissions, secrets, injection, trust boundaries, supply chain |
| `scope` | Unrelated changes mixed in |
| `ai_quality` | The change or the replies looked AI-generated and unverified, or an AI policy was cited |
| `ci_lint` | CI or lint failures the author had to fix |
| `performance` | Allocations, complexity, hot paths, scale |
| `error_handling` | Errors ignored, without context, or logged wrongly |
| `size` | Too large to review; asked to split |

## Results

### The sample

| Project | Merged sampled | Merged with feedback | Closed sampled | AI signal, merged / closed | Median changed lines, merged / closed | Time to merge, median / 90th percentile |
|---|---|---|---|---|---|---|
| Kairos | 356 | 155 | 133 | 71 / 86 | 58 / 74 | 10.5 hours / 7.7 days |
| Kubernetes | 150 | 132 | 150 | 15 / 31 | 74 / 86 | 52 hours / 41.6 days |
| Cilium | 150 | 82 | 150 | 1 / 11 | 48 / 72 | 28 hours / 20.8 days |
| etcd | 150 | 108 | 150 | 1 / 23 | 29 / 53 | 17 hours / 11.3 days |
| containerd | 150 | 80 | 150 | 8 / 30 | 47 / 54 | 46 hours / 41.8 days |
| Talos | 150 | 55 | 147 | 1 / 17 | 109 / 94 | 5.4 hours / 3.8 days |

Merged pull requests are small everywhere, and closed ones are a little larger in five of the six projects.
The time to merge varies by an order of magnitude: Talos, with a small core team that merges its own work, is fastest, and Kubernetes and containerd have a long tail of changes that wait more than a month.

### Why reviewers asked for changes

The counts are pull requests with at least one piece of feedback of that kind, merged and closed together.
The share is taken from the 791 pull requests with substantive feedback.

| Reason | Kairos | Kubernetes | Cilium | etcd | containerd | Talos | All | Share |
|---|---|---|---|---|---|---|---|---|
| design | 39 | 48 | 30 | 35 | 50 | 54 | 256 | 32% |
| correctness | 50 | 47 | 24 | 21 | 34 | 36 | 212 | 27% |
| readability | 41 | 42 | 29 | 15 | 24 | 25 | 176 | 22% |
| tests | 31 | 35 | 12 | 23 | 13 | 16 | 130 | 16% |
| process | 10 | 23 | 20 | 23 | 27 | 12 | 115 | 15% |
| docs | 17 | 13 | 13 | 16 | 14 | 13 | 86 | 11% |
| compat | 11 | 13 | 13 | 10 | 19 | 14 | 80 | 10% |
| scope | 5 | 13 | 5 | 13 | 7 | 2 | 45 | 6% |
| ci_lint | 9 | 7 | 3 | 8 | 12 | 0 | 39 | 5% |
| ai_quality | 0 | 9 | 10 | 12 | 4 | 1 | 36 | 5% |
| security | 23 | 1 | 1 | 0 | 2 | 7 | 34 | 4% |
| performance | 4 | 10 | 1 | 4 | 7 | 2 | 28 | 4% |
| error_handling | 5 | 4 | 2 | 3 | 9 | 2 | 25 | 3% |
| size | 5 | 5 | 2 | 3 | 6 | 4 | 25 | 3% |
| Pull requests with feedback | 151 | 162 | 98 | 118 | 137 | 125 | 791 | |

Design comes first in four of the six projects and second in the other two.
Process feedback, such as a missing sign-off or template, is frequent but is the kind of check that CI can do instead of a person.
Security feedback is concentrated in Kairos, where agent reviewers check every pull request for secrets and trust boundaries; in the other projects it rarely appears in public review.

### Why pull requests were closed

| Closure | Kairos | Kubernetes | Cilium | etcd | containerd | Talos | All | Share |
|---|---|---|---|---|---|---|---|---|
| superseded or duplicate | 42 | 24 | 30 | 26 | 28 | 30 | 180 | 20% |
| abandoned or stale | 12 | 12 | 54 | 16 | 42 | 14 | 150 | 17% |
| withdrawn by the author | 20 | 15 | 28 | 30 | 19 | 23 | 135 | 15% |
| rejected: design | 8 | 22 | 8 | 19 | 19 | 29 | 105 | 12% |
| rejected: quality | 6 | 2 | 4 | 5 | 7 | 16 | 40 | 5% |
| rejected: AI policy or AI quality | 1 | 8 | 5 | 10 | 4 | 1 | 29 | 3% |
| rejected: too big | 0 | 1 | 0 | 0 | 0 | 0 | 1 | 0% |
| no stated reason | 44 | 66 | 21 | 44 | 31 | 34 | 240 | 27% |
| Closed pull requests | 133 | 150 | 150 | 150 | 150 | 147 | 880 | |

Only one closed pull request in five was rejected on its merits.
The largest group, duplicates and superseded work, is wasted effort that a claim on the issue and a search for open pull requests would have avoided.
Among explicit rejections, design outnumbers quality by more than two to one.

### Pull requests with an AI signal

| | Kairos | Kubernetes | Cilium | etcd | containerd | Talos | All |
|---|---|---|---|---|---|---|---|
| Closed: superseded | 31 | 1 | 0 | 1 | 7 | 3 | 43 |
| Closed: rejected, AI | 1 | 8 | 4 | 10 | 4 | 1 | 28 |
| Closed: rejected, design | 7 | 7 | 1 | 2 | 1 | 5 | 23 |
| Closed: abandoned | 9 | 1 | 4 | 2 | 3 | 0 | 19 |
| Closed: withdrawn | 4 | 0 | 0 | 2 | 8 | 2 | 16 |
| Closed: rejected, quality | 5 | 1 | 0 | 1 | 0 | 0 | 7 |
| Closed: no stated reason | 29 | 13 | 2 | 5 | 7 | 6 | 62 |
| Feedback: correctness | 31 | 6 | 1 | 1 | 3 | 2 | 44 |
| Feedback: design | 14 | 7 | 5 | 2 | 3 | 7 | 38 |
| Feedback: process | 8 | 9 | 1 | 9 | 7 | 3 | 37 |
| Feedback: tests | 23 | 5 | 2 | 2 | 3 | 0 | 35 |
| Feedback: AI quality | 0 | 9 | 6 | 12 | 4 | 1 | 32 |
| Feedback: readability | 18 | 2 | 2 | 1 | 4 | 0 | 27 |

Two patterns stand apart.
In Kubernetes, etcd, Cilium and containerd, AI-written pull requests from outside contributors are closed under an AI policy, usually after a short exchange and often in batches.
In Kairos, where agents work under declared accounts and their reviews are part of the process, no pull request was closed for being AI-written; review of agent work is about correctness and tests, and agent pull requests are closed mostly because another agent's pull request superseded them.

## Examples

Each line links a pull request and paraphrases the reviewer's point.

### Design and purpose

- [kubernetes#137573](https://github.com/kubernetes/kubernetes/pull/137573): a 6,300-line API and controller was opened before the design had consensus; the reviewer asked for agreement on the design first.
- [kubernetes#133951](https://github.com/kubernetes/kubernetes/pull/133951): a package-level guard would break running several API servers in one process, and it did not prevent the double initialization it targeted.
- [etcd#20613](https://github.com/etcd-io/etcd/pull/20613): the maintainers asked for the iterator API to land in the Kubernetes client before etcd adopted it.
- [containerd#14616](https://github.com/containerd/containerd/pull/14616): making erofs the default snapshotter was held for lack of consensus and for upgrade and downgrade safety.
- [containerd#13540](https://github.com/containerd/containerd/pull/13540): skipping a pids limit of zero contradicts the OCI runtime specification, where zero is valid.
- [talos#14138](https://github.com/siderolabs/talos/pull/14138): a machine-level setting was pushed into a cluster-wide manifest, which is not how the configuration flows.
- [talos#14757](https://github.com/siderolabs/talos/pull/14757): the LUKS2 memory cost cannot be lowered unconditionally; the author's own measurement then showed the premise was wrong.
- [AuroraBoot#686](https://github.com/kairos-io/AuroraBoot/pull/686): an agent's change missed the purpose of the ticket, and a maintainer asked to close it.

### Correctness and tests

- [kubernetes#141906](https://github.com/kubernetes/kubernetes/pull/141906): a maintainer showed that the change would delete the wrong volume claim under one retention policy.
- [kubernetes#139601](https://github.com/kubernetes/kubernetes/pull/139601): a reviewer asked to fold a new test into the existing ones, because agents make near-identical one-off tests cheap and the suite fills with them.
- [kairos#4604](https://github.com/kairos-io/kairos/pull/4604): a test passed by accident and did not reach the code it claimed to cover; a bot reviewer reproduced the problem before merge.
- [AuroraBoot#811](https://github.com/kairos-io/AuroraBoot/pull/811): the agent reviewer found that the test avoided the fixed path and that a cancelled context still leaked the server.
- [kairos#5045](https://github.com/kairos-io/kairos/pull/5045): a hardening test only tested itself and was not tied to a real image.
- [cilium#41484](https://github.com/cilium/cilium/pull/41484): new unit tests exercised only the standard library.
- [kairos-agent#1324](https://github.com/kairos-io/kairos-agent/pull/1324): a coverage pull request in which about a fifth of the new tests asserted nothing.
- [etcd#20931](https://github.com/etcd-io/etcd/pull/20931): a deflake that added a wait barely changed the failure rate; random sleeps are not a fix.
- [containerd#12292](https://github.com/containerd/containerd/pull/12292): a buffer-size change came without benchmark data showing that it helps.
- [cilium#41598](https://github.com/cilium/cilium/pull/41598): reviewers asked about upgrade and downgrade impact and for a reproduction proving the fix.

### Security

- [AuroraBoot#771](https://github.com/kairos-io/AuroraBoot/pull/771): the reviewer found the admin password sent to nodes in a URL query parameter and a race on the signing key.
- [kairos#6321](https://github.com/kairos-io/kairos/pull/6321): a CI artifact was downloaded into a workspace that also ran checked-in scripts with cloud credentials loaded.

### Scope and size

- [containerd#12226](https://github.com/containerd/containerd/pull/12226): a 1,900-line tracing change was asked to drop unrelated refactoring and start with a much smaller first patch.
- [cilium#46474](https://github.com/cilium/cilium/pull/46474): merged after reviewers asked to split the change, remove unrelated additions and use the shared test framework.
- [AuroraBoot#526](https://github.com/kairos-io/AuroraBoot/pull/526): a 50,000-line draft went stale and was later landed as a rebased, narrower pull request.
- [kairos-agent#1311](https://github.com/kairos-io/kairos-agent/pull/1311): a reviewer asked to move an unrelated dependency bump out of a bug fix.

### AI-written changes

- [kubernetes#137589](https://github.com/kubernetes/kubernetes/pull/137589): closed under the AI policy; the change referenced fields and types that do not exist and did not compile.
- [kubernetes#137528](https://github.com/kubernetes/kubernetes/pull/137528): the reviewer asked what error the author, not the tool, had seen, and found the explanations invented.
- [kubernetes#139598](https://github.com/kubernetes/kubernetes/pull/139598): one of several feature-gate removals opened within an hour without disclosure or consulting the owning SIG.
- [etcd#21371](https://github.com/etcd-io/etcd/pull/21371): an automated tool opened a batch of pull requests; the author apologised and closed them after a reviewer linked the AI guidance.
- [etcd#20394](https://github.com/etcd-io/etcd/pull/20394): an optimisation changed behaviour, misused benchmarks, and the replies to review looked generated.
- [cilium#50588](https://github.com/cilium/cilium/pull/50588): closed as automated activity under the AI policy despite a detailed test write-up.
- [cilium#48610](https://github.com/cilium/cilium/pull/48610): merged after the maintainer asked to rewrite or drop comments written in the "X is Y, not Z" cadence of a model.
- [containerd#14112](https://github.com/containerd/containerd/pull/14112): closed because the commit named a model as co-author, which the project forbids.
- [containerd#14069](https://github.com/containerd/containerd/pull/14069): the generated analysis was wrong, and the fix was already covered by other pull requests.
- [talos#12213](https://github.com/siderolabs/talos/pull/12213): closed as AI-generated and unrelated to its stated goal.
- [talos#14144](https://github.com/siderolabs/talos/pull/14144): the maintainer asked the author not to submit generated changes without reading them; the issue had already stated the design position.
- [kairos#4032](https://github.com/kairos-io/kairos/pull/4032): an integration guide referenced a command-line tool that an LLM had invented.
- [AuroraBoot#769](https://github.com/kairos-io/AuroraBoot/pull/769): an agent withdrew its own change after its own QA showed that the option it set does not apply to that kind of initramfs.
- [kairos#5461](https://github.com/kairos-io/kairos/pull/5461): an agent reviewer approved, then withdrew the approval after a QA boot showed the hostname still reverted after reboot.
