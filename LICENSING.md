# Licensing

HeimdallOS started as a fork of Talos Linux, which is licensed under the Mozilla Public License 2.0 (MPL-2.0).
We want the project to move to the Apache License 2.0 over time, because Apache-2.0 is the standard license of the cloud native ecosystem and puts no file-level obligations on the companies that build products on HeimdallOS.
This document explains which license applies to which file and how a file inherited from Talos can move to Apache-2.0.

## Which license applies to a file

The SPDX header at the top of a file states its license.

New files carry this header (with the comment syntax of the language):

```go
// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.
```

Files inherited from Talos carry the MPL-2.0 notice:

```go
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.
```

MPL-2.0 applies file by file.
When you change a file that carries the MPL-2.0 notice, the whole file, your changes included, stays under MPL-2.0.
When you write a new file, you can license it under Apache-2.0 even if it calls code from MPL-2.0 files.
Section 3.3 of the MPL calls such a combination a "Larger Work" and allows it.

The CI pipeline checks these rules on every pull request:

- Every commit must have a `Signed-off-by` line that matches the commit author (the DCO check).
- Every new source file must have the `SPDX-License-Identifier: Apache-2.0` header, except a byte-identical restoration from verified upstream history.
- A restored file must match a regular file in the pinned upstream fork point or an ancestor. The check prints the matching commit. It rejects unrelated MPL additions, modified restorations, and missing provenance; mutable refs and Git replace objects cannot establish provenance.
- A file that git detects as a copy or a rename of an MPL-2.0 file must keep the MPL-2.0 notice. A copy is also a new file: it must satisfy the exact-upstream provenance rule, even when Git detects similarity to an existing file.
- A modified file that had the MPL-2.0 notice must keep it.

The check lives in [hack/heimdall/check-licenses.sh](hack/heimdall/check-licenses.sh), and you can run it locally before you push.

## How an inherited file moves to Apache-2.0

Nobody can relicense another author's code without that author's permission, so an MPL-2.0 file can move to Apache-2.0 in two ways.

**The authors agree.**
If every person and company that holds copyright in a file agrees to relicense it, we change the header.
`git log --follow` and `git blame` show who wrote the file.
Most Talos code was written by employees of Sidero Labs, so Sidero Labs (now part of Yardi) holds the copyright in most of it.
We will ask Sidero Labs to grant the relicensing of its code, and we will ask other authors in a [tracking issue](https://github.com/HeimdallOS/heimdall/issues), where each author can confirm their agreement in a comment.
We record every agreement in [RELICENSING.md](RELICENSING.md).

**The community replaces the file.**
If the authors do not agree, or cannot be reached, we write a new implementation of the same functionality and delete the old file.
To keep the new code independent of the old code, we split the work between two people:

1. A specifier reads the MPL-2.0 code and writes a description of its behaviour: the public interface, the inputs and outputs, the error cases, and black-box tests. The description contains no code from the original file.
2. An implementer who has not read the original file writes new code from that description, under Apache-2.0.
3. The new file has a new path or name. The old file is deleted in the same pull request.

The pull request links the description and states that the implementer did not use the original code.
Wire formats, API field numbers and configuration keys stay the same, because compatibility with Talos is one of our goals and interfaces needed for interoperability are not protected by copyright.

## What we replace first

Every rewritten file stops receiving fixes from Talos automatically, so we start with the parts where we diverge from Talos anyway:

1. Services that Talos depends on and that are not open source, such as the discovery service.
2. Build tooling and packaging.
3. Components that we change for our own features.

Core components such as `machined` and its controllers come last, after the project has its own release process and tests.

## Testing, CI and AI tooling

Everything that HeimdallOS writes to build, test and develop the system is public and licensed under Apache-2.0, the same as new code.
That covers the test harnesses, our workflows (`.github/workflows/heimdall-*.yaml`), the scenarios in `tests/scenarios`, the security stand in `tests/redteam` with the prompts its attacker agent receives, the procedures for agents in [HeimdallOS/skills](https://github.com/HeimdallOS/skills), and the agent conventions in [HeimdallOS/.github](https://github.com/HeimdallOS/.github) from which `AGENTS.md` is generated.
Anyone can read how a release was tested and run the same tests on their own hardware.

The only thing we keep private is the detail of a vulnerability that is still open.
It stays in a private security advisory until the release with the fix is out, as [SECURITY.md](SECURITY.md) describes.

The license check covers these files too.
A new workflow, a YAML or JSON file under `tests/scenarios` or `tests/redteam`, and a prompt under `tests/redteam/prompts` must carry the Apache-2.0 SPDX header in its first 15 lines.
Markdown takes it as an HTML comment, `<!-- SPDX-License-Identifier: Apache-2.0 -->`.
JSON has no comments, so a JSON file puts the header into a `"$comment"` key, which JSON Schema reserves for comments, or into a file next to it named `<file>.license`.

## Dependencies

Go libraries under MPL-2.0, such as `github.com/cosi-project/runtime` and libraries under `github.com/siderolabs/`, can stay as dependencies while we use them without modification.
The Linux kernel and other GPL components in the system images keep their own licenses.
