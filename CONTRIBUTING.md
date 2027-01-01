# Contributing

Thank you for helping with HeimdallOS.
Bug reports, documentation, reviews, tests and code are all welcome, and so is your time at the weekly community meeting.
The community meeting runs every Tuesday at 20:00 Almaty time (15:00 UTC) on [Google Meet](https://meet.google.com/fzo-kznk-eap); the [community calendar](https://heimdallos.github.io/meeting/) shows it in your time zone.

## Developer Certificate of Origin

Every commit needs a [Developer Certificate of Origin](https://developercertificate.org/) sign-off.
Add it with `git commit --signoff`.
The sign-off must match the commit author, and the CI pipeline rejects pull requests with unsigned commits.

## Licenses of new and changed files

New source files are licensed under Apache-2.0 and start with this header, in the comment syntax of the language:

```go
// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.
```

Files inherited from Talos keep their MPL-2.0 notice when you change them.
[LICENSING.md](LICENSING.md) explains why and describes how an inherited file can move to Apache-2.0.
Run `hack/heimdall/check-licenses.sh` before you push to check the sign-off and the headers locally.

## Tools you use

You can write code with any tools you like, including AI assistants.
If you use AI, name the exact model in the pull request. [AI_POLICY.md](AI_POLICY.md) says which models we ask for and how to check a change before you open it.
You are responsible for what you submit: you must understand every line, have tested it, and answer review comments yourself.
The DCO sign-off is your statement that you have the right to submit the contribution.
[docs/development-process.md](docs/development-process.md) describes the agent skills, the tracker bot, QA verdicts, the weekly edge release and votes.

## Your first contribution

1. Read the [README](README.md) to learn what HeimdallOS is and where it is going.
2. Pick an issue labelled `good first issue`, or ask at the weekly community meeting or in [GitHub Discussions](https://github.com/HeimdallOS/heimdall/discussions) what needs help. Comment on the issue so that others know you are working on it.
3. Fork the repository, create a branch, and make your change.
4. Build and test it locally (see below), and keep the output for the pull request.
5. Open a pull request and fill in the template. A maintainer reviews it, usually within a few days. If nobody has answered in a week, mention it at the community meeting.

Small fixes, such as typos, documentation and error messages, do not need an issue first.
For a larger change, open an issue or a discussion first, so that we can agree on the approach before you write the code.

## Building and testing

The build runs entirely in containers, so you need Docker with Buildx and GNU Make, and nothing else.

```bash
make help          # list the available targets
make talosctl      # build the command-line client into _out/
make unit-tests    # run the unit tests
make lint          # run the linters
hack/heimdall/check-licenses.sh origin/main HEAD   # check the sign-off and license headers
```

A full build of the system image takes a lot of CPU, memory and disk.
You do not need it for most changes.

## Commit messages

Write the subject in the form `type(scope): description`, for example `fix(machined): retry the disk mount after a timeout`.
Use one of these types: `feat`, `fix`, `docs`, `refactor`, `test`, `chore`, `ci`, `perf`.
In the body, explain why the change is needed; the diff already shows what changed.

## Code of conduct

Everyone who takes part in HeimdallOS follows the [code of conduct](CODE_OF_CONDUCT.md).
