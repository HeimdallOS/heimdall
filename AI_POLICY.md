# AI contribution policy

We are glad about every contribution, whether you wrote it by hand or with AI.
Most of HeimdallOS is written with AI agents too.

What counts for us is the quality of the change.
Reviewers' time, tokens and CI machines are limited, and so is your own time.
The rules below are there so that nobody spends them twice on the same work.
They apply to the maintainers as well.

## The contribution is yours

You can use any tools to prepare a contribution, including AI assistants and agents.
The contribution is still yours: you sign it off under the [Developer Certificate of Origin](https://developercertificate.org/), you understand every line of it, you have tested it, and you answer review comments yourself.

Before you answer that a comment is fixed, look at the code you pushed.
An agent sometimes says so when it is not.

## Say which model you used

Say in the pull request:

- which tool and which exact model wrote the change, for example "Kiro with Claude Opus 5.5". The tool alone is not enough, because most tools offer several models. If yours picks one for you, choose the model yourself.
- whether a person read the code before the pull request was opened.
- which model reviewed the change, if one did.

For example: "Written with Claude Code (Claude Opus 5.6), reviewed with Codex (GPT Astra). I read the diff before pushing." or "Opened by our bot account, written with Claude Code (Claude Opus 5.6). No person has read the code yet."
If several models worked on it, say what each of them did.

Disclosure is never a reason to close a pull request.
It tells reviewers where to look harder.

## Please use a strong model

We strongly ask you to write code with a model that is at least as strong as Opus from Anthropic or Astra from OpenAI.
With a weaker one, more of the work moves into the review.

This is a request, not a condition.
If you have no access to such a model, say so and open the pull request anyway.
We will check it more closely, so it may take longer.

## Test before you push

Every push starts the CI again, and the long tests share a few machines.
Please run the full set of tests locally first, and put your fixes into one push instead of many small ones:

```bash
make lint
make unit-tests
hack/heimdall/check-licenses.sh origin/main HEAD
```

Put the output into the pull request. The template has a collapsed block for it.
If it is long, the summary and the failures are enough.
Remove tokens, addresses and host names first.

Some suites need a Linux kernel 6.x or newer, and not every machine can run everything.
In that case, run the packages you changed with `make unit-tests TESTPKGS=<package>` and write down what you left out.
If a test fails on main too, say that.

## Let a second model review it

Ideally, another model reviews the change before you open the pull request.
Use a different model in a new session, because a model tends to accept its own output.
The [`code-review` skill](https://github.com/HeimdallOS/skills/blob/main/skills/code-review/SKILL.md) and [docs/process/code-review.md](docs/process/code-review.md) say what to look for.
Write down what it found and what you did about it.

If you skip this step, we have to do it ourselves, and your pull request waits longer.

## How we decide

Everybody may comment on a pull request, and good reviews help us a lot.
The maintainers alone decide how a change is reviewed and whether it is merged.
We review it on its merits, and we say why when we decline it.

A pull request that the author cannot explain, that was not tested, or that reports a problem the author did not reproduce may be closed.

If you have several pull requests open, please finish those before you open new ones.

## Agents and bot accounts

Agents follow `AGENTS.md` in the repository root.
Bot accounts are welcome when a named maintainer or contributor is responsible for them and the account's profile says who that is.
Accounts that open pull requests or issues without a responsible person behind them are blocked.
