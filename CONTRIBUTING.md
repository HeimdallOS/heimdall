# Contributing

Thank you for helping with HeimdallOS.
Bug reports, documentation, reviews, tests and code are all welcome, and so is your time at the weekly community meeting.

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
You are responsible for what you submit: you must understand every line, have tested it, and answer review comments yourself.
The DCO sign-off is your statement that you have the right to submit the contribution.

## Development

The build runs entirely in containers.
Run `make help` to see the available targets.
Before you open a pull request, run `make lint` and `make unit-tests`.
