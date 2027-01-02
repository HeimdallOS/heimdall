# AI contribution policy

You can use any tools to prepare a contribution, including AI assistants and agents.
The contribution is still yours: you sign it off under the [Developer Certificate of Origin](https://developercertificate.org/), you understand every line of it, you have tested it, and you answer review comments yourself.

Say in the pull request that AI was used, which tool, and whether a person read the code before the pull request was opened. For example: "Written with Claude Code; I read the diff before pushing." or "Opened by our bot account; no person has read the code yet." Disclosure is never a reason to close a pull request. It tells reviewers where to look harder.

Which model you use is up to you, and we judge the change, whatever wrote it.
As a baseline at the beginning of 2027, we have models such as Opus from Anthropic and Astra from OpenAI in mind.
With a weaker one, plan more time to check its work before you push.
This is not a requirement, and the names will change.

Run the tests locally before you push, and put the output into the pull request. The template has a collapsed block for it:

```bash
make lint
make unit-tests
hack/heimdall/check-licenses.sh origin/main HEAD
```

If the output is long, the summary and the failures are enough.
Remove tokens, addresses and host names first.
Some suites need a Linux kernel 6.x or newer. If you cannot run everything, test the packages you changed with `make unit-tests TESTPKGS=<package>` and say what you left out.

Agents follow `AGENTS.md` in the repository root. Bot accounts are welcome when a named maintainer or contributor is responsible for them and the account's profile says who that is.

Maintainers review a pull request on its merits.
Everybody may comment on it, and the maintainers decide whether it is merged.
A pull request that the author cannot explain, that was not tested, or that reports a problem the author did not reproduce may be closed.
Accounts that open pull requests or issues without a responsible person behind them are blocked.
