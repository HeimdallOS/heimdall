# How HeimdallOS is developed

Most changes to HeimdallOS are written with AI coding agents, and the people who review them are few.
The process below keeps that workable: agents follow tested procedures, a bot does the routine work in the tracker, testers record verdicts in a fixed form, and a weekly build gives everyone something recent to try.
Every check described here is informational.
None of them is a required status check, so none of them can block a merge; the maintainers decide.

The process is modelled on the one that Kairos, another immutable Linux distribution for Kubernetes, uses for the same reasons.

## Agent conventions and skills

`AGENTS.md` in each repository tells an agent how to work on HeimdallOS: licensing, commits, testing, and the mistakes that are easy to make.
It is generated from `agent-conventions/` in [HeimdallOS/.github](https://github.com/HeimdallOS/.github), so a rule changes in one place for every repository.

[HeimdallOS/skills](https://github.com/HeimdallOS/skills) holds the procedures that an agent follows for common tasks: writing a design document, adding a configuration document or a controller, writing an integration test or a scenario, running the end-to-end tests on our runners, writing documentation from a live run, triaging an issue and reviewing a pull request.
Each procedure is a `SKILL.md` file that Claude Code loads by itself when the task matches; its README explains how to install them.

## Pull request titles

The `pr-title` workflow checks that the title of a pull request is a Conventional Commit subject, such as `fix(network): keep the VLAN on a bond after upgrade`.
Release notes are built from these titles, so a clear title saves work at release time.
When the title does not match, the check still passes, shows a warning, and explains the expected form in its summary.

## The tracker bot

The `heimdall-bot` workflow runs every morning at 07:00 UTC and does four things with simple rules and the `gh` command-line tool:

1. It adds up to three `area/...` labels to a new issue that has none, chosen by keywords in the title and the description.
2. When a new bug report says nothing about the version, the machine configuration or the logs, it asks for the missing pieces in one comment and adds the `needs-info` label.
3. When the title of a new issue is close to the title of an older one, it links the older issues in one comment and adds the `possible-duplicate` label.
4. It adds the `stale` label and one comment to a pull request without activity for 30 days, and removes the label after the author pushes a commit or replies.

The bot comments with the workflow token, so its comments come from `github-actions`, and each ends with a note that a bot wrote it.
It never closes an issue or a pull request.
The rules live in `hack/heimdall/bot/heimdall_bot.py`, with tests next to it.
To see what the bot would do without letting it change anything, run the workflow by hand with `dry_run` checked:

```sh
gh workflow run heimdall-bot.yaml -R HeimdallOS/heimdall -f dry_run=true -f days=30
```

## QA verdicts

A tester, a person or an agent, checks a change on a real cluster and posts the result as a comment on the pull request or the issue.
The comment starts with a heading line and continues with the evidence:

```markdown
### QA Result: PASS

Tested v1.15.0-edge.20261214 on a three-node QEMU cluster.
Steps: applied the bond patch from the description, rebooted node 2, checked `talosctl get links`.
Recording: <link to the asciinema recording>. Logs: <link to the support bundle>.
```

`FAIL` means that the change does not work as described, and `BLOCKED` means that it could not be tested, for example because the cluster did not boot; the comment says why.
The `qa-verdicts` workflow collects these comments whenever one is posted, edited or deleted.
It sets the label `qa: pass`, `qa: fail` or `qa: blocked` after the latest verdict and, on a pull request, publishes the "QA verdicts" check on the head commit with a table of all verdicts.
The check passes when the latest verdict is `PASS` and is neutral otherwise.
A verdict belongs to the commit that was tested, so a new commit in the pull request has no "QA verdicts" check until a tester posts a verdict for it; the label stays and shows the last verdict.

### The QA board

A project board named "QA" in the organization shows what waits for testing.
The workflow token cannot create or change organization projects, so a maintainer creates the board once:

1. Give the GitHub CLI access to projects. In a terminal, run `gh auth refresh -s project` and confirm the code in the browser.
2. Create the board and link it to the repository:

   ```sh
   number=$(gh project create --owner HeimdallOS --title QA --format json --jq .number)
   gh project link "${number}" --owner HeimdallOS --repo HeimdallOS/heimdall
   gh project edit "${number}" --owner HeimdallOS --visibility PUBLIC
   ```

3. Open the board, open the Status field, and rename its options to "Ready for QA", "In QA", "Pass", "Fail" and "Blocked".
4. In the board's menu, open Workflows and turn on "Auto-add to project" for `HeimdallOS/heimdall` with the filter `is:pr is:open label:"needs qa"`, so that a pull request labelled `needs qa` appears on the board.

Testers then move a card when they start and when they post a verdict.

## Weekly edge release

An edge release is a build of the current main branch for people who want to test what is coming.
It is a prerelease, it is not supported, and it should not run in production.

The `e2e-qemu` workflow runs on main every Sunday at 18:00 UTC: it builds the images, boots a QEMU cluster on our runners and runs the short integration tests.
On Monday at 06:00 UTC the `edge-release` workflow looks at the recent commits on main, newest first, and picks the first one whose checks all finished without failure and whose `e2e-qemu` run succeeded.
Checks of the pull request that brought the commit to main count as well, and the informational checks described on this page do not count.
It then starts the release workflow for that commit with the version `v1.15.0-edge.<YYYYMMDD>`.
The release workflow builds the images, tests them in QEMU again, publishes them to `ghcr.io/heimdallos`, signs them and creates a GitHub prerelease with a tag.

When no recent commit qualifies, or the chosen commit already has an edge release, the workflow writes the reason into its summary and stops.
The summary always lists the commits it considered and why each was or was not chosen.
To see which commit it would pick today without starting a release, run it by hand:

```sh
gh workflow run heimdall-edge.yaml -R HeimdallOS/heimdall -f dry_run=true
```

## Votes with GitVote

[GitVote](https://github.com/cncf/gitvote) is a GitHub app, used by many CNCF projects, that runs binding votes in issues and pull requests.
`.gitvote.yml` in this repository configures it after [GOVERNANCE.md](../GOVERNANCE.md):

| Command | Used for | Passes when |
|---|---|---|
| `/vote` | Adding or removing a maintainer | two thirds of all maintainers vote in favour within two weeks |
| `/vote-governance` | Changes to GOVERNANCE.md, LICENSING.md, `.gitvote.yml` or the owners of the organization | two thirds of all maintainers vote in favour within two weeks |
| `/vote-majority` | An ordinary decision that lazy consensus did not settle | more maintainers vote in favour than against within one week |

Only the maintainers listed in `.gitvote.yml` have binding votes; the list repeats [MAINTAINERS.md](../MAINTAINERS.md), and a pull request that changes one changes the other.
A governance change is announced two weeks before the vote: open the pull request, post a link to it in the Announcements category of GitHub Discussions, and comment `/vote-governance` when the two weeks have passed.
GitVote then posts a comment that maintainers vote on with reactions, reports the result when the vote closes, and announces it in the same Discussions category.
GOVERNANCE.md also gives maintainers who work for one employer at most one third of the votes; GitVote cannot count that, so the maintainers check the tally by hand when an employer has more than one maintainer.

GitVote reads the configuration only after the app is installed, and installing an app on the organization is a decision of its owners.
An owner installs it once:

1. Open <https://github.com/apps/gitvote> and choose Install.
2. Choose the HeimdallOS organization and give the app access to the `heimdall` repository only.
3. Check the installation: comment `/vote` in a test issue, see that GitVote replies with a vote, and cancel it with `/cancel-vote`.
