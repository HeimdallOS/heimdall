<!-- SPDX-License-Identifier: Apache-2.0 -->

# How we develop HeimdallOS with AI agents

Most code in HeimdallOS is written by AI coding agents, and a small group of maintainers decides what goes in.
The process below exists so that this stays safe for the people who run HeimdallOS in production: agents work from written conventions and tested procedures, people review every change, CI checks what a reviewer would otherwise have to remember, and every release is tested on real clusters before anyone is asked to install it.
Everything that drives the process is public and licensed under Apache-2.0: the conventions, the procedures, the workflows, the test scenarios and the prompts of the security stand (see [LICENSING.md](../../LICENSING.md#testing-ci-and-ai-tooling)).

We modelled the process on the one used by [Kairos](https://github.com/kairos-io), another immutable Linux distribution for Kubernetes, which develops largely with agents too.
This page describes how HeimdallOS applies it.
The mechanics of the bot, QA verdicts, edge releases and votes are in [docs/development-process.md](../development-process.md).

## Agents follow written conventions and shared skills

Every repository has an `AGENTS.md` that tells an agent how to work on HeimdallOS: how files are licensed, how commits are signed off, how to test a change, and which mistakes are easy to make.
The common part is generated from [HeimdallOS/.github](https://github.com/HeimdallOS/.github/tree/main/agent-conventions), so a rule changes in one place, and each repository adds its own notes below it.
The `agents-md` workflow reports when a repository's copy is out of date.

[HeimdallOS/skills](https://github.com/HeimdallOS/skills) holds procedures that an agent follows for recurring tasks: writing a design document, adding a configuration document or a controller, writing an integration test or a scenario, running the end-to-end tests on our runners, writing documentation from a live run, triaging an issue and reviewing a pull request.
Each procedure was tried on a real task before it was published, and Claude Code loads it by itself when a task matches.
When an agent gets something wrong in a way that a rule would have prevented, we add the rule to the conventions or the procedure, not to one pull request.

## Maintainers review every change

An agent opens a pull request like any contributor, and the [AI policy](../../AI_POLICY.md) applies: the pull request says which tool and which model wrote it and whether a person read the code before it was opened, and it carries the results of a local test run.
A bot account works under a named maintainer or contributor, who answers for what it submits.
Every merge into main is a maintainer's decision, made on the change itself, its checks and its QA verdicts, and the maintainer who merges answers for it.
A larger change starts with a design document in `docs/design/`, and the maintainers agree on it before the code is written.
What a reviewer checks, which evidence a pull request carries, and how an agent reviewer and a maintainer share the work are described in [code-review.md](code-review.md); the research behind those rules is in [code-review-evidence.md](code-review-evidence.md).

### Go code gets a maintainer review for readability

Code that works but is hard to follow is the most common weakness of code written by agents, so readability has its own step.
Every pull request that adds or changes Go code is reviewed against the [Go code style](code-style.md) before it is merged, by a maintainer or by an agent working in the maintainer role of [agent-proof](https://github.com/tym83/agent-proof), whose findings a maintainer reads.
The review looks at what a linter cannot judge: whether names say what things do, whether each function has one job, whether comments explain why, whether errors carry context, and whether the tests describe behaviour.
The author ticks the code style box in the pull request template after the review, and a reviewer blocks on readability as they block on bugs.

## CI checks what reviewers would otherwise have to remember

Every pull request runs these workflows on GitHub-hosted runners or on our own runners with hardware virtualization:

| Workflow | What it checks |
|---|---|
| `dco-and-licenses` | Every commit is signed off by its author, new files carry the Apache-2.0 header, and files inherited from Talos keep their MPL-2.0 notice |
| `heimdall-lint` | The Go files we wrote follow the [code style](code-style.md): function size and complexity, error wrapping, documented exports, no panics in services, no TODO without an issue |
| `inventory` | The feature inventory matches the code, and the coverage report shows which features no scenario exercises |
| `security` | Known vulnerabilities in the code and its dependencies, reported to the Security tab |
| `pr-title` | The title is a Conventional Commit subject, from which the release notes are built |
| `e2e-qemu` | Builds the images, boots a QEMU cluster and runs the integration tests; it runs when a pull request has the `e2e-qemu` label and every Sunday on main |

A change to boot, installation or upgrade needs the QEMU run, because a unit test cannot show that a node boots.
The test levels, the fault library and the schedule of longer runs are described in the [test strategy](../testing/strategy.md).

## QA verdicts

A tester, a person or an agent, checks a change or a build on a real cluster and posts the result as a comment that starts with `### QA Result: PASS`, `### QA Result: FAIL` or `### QA Result: BLOCKED`, followed by the evidence: the build that was tested, the steps, a terminal recording and the logs.
A workflow collects these comments into a label and a check on the pull request, so a reviewer sees the latest verdict next to the CI results.
Agents run the release scenarios from the [release process](releases.md#what-a-release-must-pass) the same way and post their verdicts in the same form, and a release ships only when none of them is `FAIL`.

## The tracker bot

A bot does the routine work in the issue tracker every morning.
It labels new issues by area, asks a bug report for the version, the configuration or the logs when they are missing, points to likely duplicates and marks pull requests that have been idle for 30 days.
It never closes anything, and every comment it writes says that a bot wrote it, so the decisions stay with people.

## Weekly edge releases

Every Monday a workflow picks the newest commit on main whose checks passed and whose QEMU run succeeded on Sunday, and builds an edge release from it, such as `v1.15.0-edge.20261214`.
The edge release is a signed prerelease with the same images as a stable release.
It gives testers and agents a recent build to run scenarios against, and it shows each week that main can still be released.
Stable releases and support windows are described in [releases.md](releases.md).

## The security stand

A separate stand keeps a cluster of each supported release line running on isolated infrastructure and attacks it continuously.
Deterministic checks cover known attack classes, and an AI attacker agent looks for what the checks miss, while fault-injection scenarios disturb the same clusters.
The stand, its attack prompts and its reports are public; the details of a vulnerability stay in a private advisory until the release with the fix is out, as [SECURITY.md](../../SECURITY.md) describes.
The design is [design 0003](https://github.com/HeimdallOS/heimdall/pull/41).

## Documentation comes from live runs

Every page that tells a user to do something was carried out on a real HeimdallOS cluster before it was written.
Commands and their output are copied from that run, terminal steps come with an `asciinema` recording, and visual steps come with a screenshot.
Reference pages, such as the configuration fields and the command-line flags, are generated from the code.
The documentation and the test reports are published at [heimdallos.github.io](https://heimdallos.github.io/docs/).
We do not copy or paraphrase the Talos documentation, which has no license; we write from our own runs.
