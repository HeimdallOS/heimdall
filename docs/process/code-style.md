<!-- SPDX-License-Identifier: Apache-2.0 -->

# Go code style

HeimdallOS code should read as if a careful senior engineer wrote it for the colleague who will maintain it in five years.
Most of our code is written by AI agents, and agents produce code that works long before it reads well: long functions that do four things, comments that repeat the line below them, errors returned without a word of context.
This page sets the standard that people and agents follow, the `heimdall-lint` workflow checks what a linter can check, and a maintainer checks the rest in review before a pull request is merged.

The rules apply to Go code that HeimdallOS writes, which is every file with the Apache-2.0 header and `Copyright The HeimdallOS Authors.`
Code inherited from Talos keeps its own style; when you change an inherited file, follow the style around you and do not reformat code you did not otherwise touch.

## The guides we build on

We follow three public guides and do not repeat them here.
Read them once; a reviewer may point to them in a comment.

- [Effective Go](https://go.dev/doc/effective_go) explains the idioms of the language: naming, interfaces, errors and concurrency.
- [Go Code Review Comments](https://go.dev/wiki/CodeReviewComments) lists the mistakes that reviewers of the Go project point out most often.
- The [Google Go Style Guide](https://google.github.io/styleguide/go/), with its [style decisions](https://google.github.io/styleguide/go/decisions) and [best practices](https://google.github.io/styleguide/go/best-practices), resolves most questions that the first two leave open.

When the guides disagree, the Google style decisions win.
The rules below are what HeimdallOS adds or insists on.

## Where new code goes

- A new service or a new API lives in its own package under `internal/app/<service>`, such as `internal/app/nodeapi` or `internal/app/diagnostics`. machined only starts it and passes it what it needs.
- New code goes into new Apache-2.0 files. Do not add a function to an MPL-2.0 file when it can live in a file of its own next to it, and never move MPL-2.0 code into an Apache-2.0 file; [LICENSING.md](../../LICENSING.md) explains why.
- Code that clients need, such as API types and client helpers, goes to `pkg/machinery`; everything else stays under `internal`, so that we can change it without breaking anyone.
- A package has one responsibility, and its name says which. Do not create `util`, `common` or `helpers` packages, and do not create a package for one function.
- An interface is declared in the package that uses it, with only the methods that package calls. `destructive.FactsClient` is an example: the reset check declares what it reads, and both `talosctl` and the node API implement it.

## Names

- Names say what a thing is or does: `assessEtcd`, `machineCAsPEM`, `checkTarget`. `process`, `handle`, `data` and `info` say nothing.
- A name does not repeat its package. A caller writes `nodeapi.Server`, so the type is `Server`, not `NodeAPIServer`.
- Initialisms keep one case: `ID`, `URL`, `HTTP`, `etcdMemberID`.
- The shorter the scope, the shorter the name: `i` in a three-line loop, `members` in a function, `DefaultCertificateValidityDuration` for a package constant.

## Functions

A reader should understand a function without scrolling and without keeping more than a few branches in mind.
The linter enforces the limits below; treat them as an alarm, not as a target.

- At most 80 lines and 50 statements (`funlen`).
- Cognitive complexity of at most 20 (`gocognit`) and cyclomatic complexity of at most 15 (`cyclop`).
- No `if` nested more than a few levels deep (`nestif`). Return early instead of nesting the main path in `else`.

When a function hits a limit, split it into steps with names, as in the examples below.
Do not silence a complexity linter with `//nolint`; if you think a long function is clearer than its parts, say why in the pull request and let a maintainer decide.

## Comments

- Every exported identifier has a comment that starts with its name and says what it is for and what the caller must know: units, ownership, when it returns an error. The `revive` rule `exported` checks that the comment exists; review checks that it says something.
- Comments inside a function explain why the code does something that is not obvious: a kernel quirk, an ordering that matters, a compatibility promise. A comment that repeats the next line is deleted.
- No commented-out code. Git remembers it.
- A `TODO` names the issue that tracks it: `// TODO(#123): drop the fallback once 1.15 is out of support`. The lint script rejects a TODO, FIXME or XXX without an issue number.

## Errors

- Wrap every error you return with what you were doing and with which object: `fmt.Errorf("reading machine type: %w", err)`. A bare `return err` is allowed only when the caller adds the context, such as a small private helper. `wrapcheck` reports an error from the standard library or a third-party package that is returned without context.
- Error strings start in lower case, do not end with punctuation, and do not begin with `error` or `failed to`, because they are read in a chain: `resetting node cp-1: reading machine type: connection refused`. Much of the code inherited from Talos writes `error getting ...`; do not copy that into new files.
- Compare errors with `errors.Is` and `errors.As`, never with `==` or a type switch, so that wrapping does not break the check (`errorlint`).
- An error a user sees says what failed, with which object, and what the user can do about it.
- Do not discard an error with `_`. If an error is harmless, handle that case explicitly and say in a comment why.
- At an API boundary, return a gRPC status or a Kubernetes API error with the right code, and keep the internal error for the log.

## Context and timeouts

- A function that does I/O or waits takes `ctx context.Context` as its first parameter and passes it on. Do not store a context in a struct, and do not create `context.Background()` inside a request path.
- Every call to the network, to a disk or to another process has a deadline. The code that knows the budget sets it with `context.WithTimeout`, next to a constant that names it, such as `destructive.FactsTimeout`.
- A goroutine stops when its context is cancelled, and the code that starts it waits for it to finish.

## Panics

A service never panics on input or on a failure of something it depends on, because a panic in machined takes the node down.
Return an error instead.
`panic` is reserved for programmer errors that are found at start-up, such as a `MustParse` of a constant, and the `forbidigo` linter reports any other use in non-test code.

## Logging

- Use the `*zap.Logger` that the service receives; do not create a global logger.
- The message is a constant, lower-case phrase that says what happened; the variable parts go into fields: `logger.Info("issued discovery service certificate", zap.Stringer("fingerprint", fingerprint))`.
- Use the same field name for the same thing across the code: `node`, `hostname`, `member_id`, `error`.
- Either log an error or return it, not both, so that each failure appears in the log once.

## Tests

- A test reads as a specification. Several cases of one behaviour go into one table, and each case is named after the behaviour it checks, not after its input.
- Assert results through the public API of the package, not its internals.
- Do not sleep to wait for something; wait for the condition, with a deadline.
- A bug fix comes with a test that fails without the fix.

## Dead code

No unused functions, parameters or options added for a future that has no issue yet.
`revive` reports unused parameters; rename one to `_` only when an interface requires it.

## Examples from our own pull requests

The examples below come from pull requests merged or reviewed in December 2026.
Each of them worked and passed review at the time; each could be clearer.

### One function, four jobs (#26, reset confirmation)

`assessEtcd` found the member list, counted the members that the reset removes, listed the nodes it could not check, and decided whether the whole cluster was reset.
It needed `//nolint:gocyclo` to pass the linter, and a reader had to hold all four loops in mind to see what the result meant.

```go
//nolint:gocyclo
func assessEtcd(nodes []NodeFacts) EtcdImpact {
	var impact EtcdImpact

	var members []EtcdMember

	for _, n := range nodes {
		if n.EtcdMembers != nil {
			members = n.EtcdMembers
			impact.Known = true

			break
		}
	}

	for _, m := range members {
		// ... 15 more lines matching members to nodes
	}
	// ... two more loops
}
```

Each step now has a name, and `assessEtcd` reads as a summary of the check:

```go
func assessEtcd(nodes []NodeFacts) EtcdImpact {
	members, known := firstEtcdMemberList(nodes)

	impact := EtcdImpact{Known: known}
	impact.Members, impact.Targeted = targetedVoters(members, nodes)
	impact.Unchecked = uncheckedNodes(nodes, known)
	impact.WholeCluster = resetsWholeCluster(nodes)

	return impact
}
```

### An error chain that reads twice (#33, discovery certificate)

The controller that issues the certificate of the in-cluster discovery service prefixed every error with `error`.
In a chain, the word repeats at every level and says nothing that the chain does not already say:

```go
return fmt.Errorf("error getting machine type: %w", err)
// controller failed: error getting machine type: error reading resource: ...
```

```go
return fmt.Errorf("reading machine type: %w", err)
// controller failed: reading machine type: reading resource: ...
```

The same controller ignored an error with `_` and `//nolint:errcheck` when it logged the certificate fingerprint.
The fingerprint is only computed for the log, so the fix is to log the error as a field rather than to hide it.

### A long handler with the steps in a row (#48, kubectl node API)

`createReset` decoded the request, validated it, checked the confirmation, assessed etcd, built the status, handled the dry run and sent the reset: about 100 lines under `//nolint:gocyclo`.
The methods of `factsClient` in the same pull request returned errors from the resource API without context:

```go
func (f factsClient) SystemDisk(ctx context.Context) (string, error) {
	res, err := safe.StateGetByID[*block.SystemDisk](ctx, f.l.machine.Resources(), block.SystemDiskID)
	if err != nil {
		return "", err
	}

	return res.TypedSpec().DevPath, nil
}
```

A user then saw `system disk: resource not found` without knowing which resource.
The clearer version names the resource, and `createReset` becomes a list of named steps, each of which returns an error with its own context:

```go
	if err != nil {
		return "", fmt.Errorf("reading system disk %s: %w", block.SystemDiskID, err)
	}
```

```go
func (l *local) createReset(ctx context.Context, k *kind, body []byte, dryRun bool) (object, error) {
	reset, mode, err := l.decodeReset(ctx, k, body)
	if err != nil {
		return nil, err
	}

	plan, err := l.planReset(ctx, k, reset, mode)
	if err != nil {
		return nil, err
	}

	reset.Status = resetStatus(plan)

	if dryRun {
		return toObject(reset.dryRun())
	}

	return l.sendReset(ctx, reset, mode)
}
```

### A comment that argues with the linter (#56, network diagnostics)

`Ping` opened the socket, sent the start event, looped over the echo requests and sent the summary, under this comment:

```go
//nolint:gocyclo,cyclop // a flat sequence of checks reads better than helpers split apart
func (s *Service) Ping(req *diagnostics.PingRequest, srv diagnostics.Diagnostics_PingServer) error {
```

A flat sequence reads well when it is a sequence of named steps.
Here the steps were 70 lines of socket options, payload construction and statistics, so the reader had to find the boundaries themselves.
Split along those boundaries, the handler says what a ping is:

```go
func (s *Service) Ping(req *diagnostics.PingRequest, srv diagnostics.Diagnostics_PingServer) error {
	probe, err := s.openPingProbe(srv.Context(), req)
	if err != nil {
		return err
	}
	defer probe.Close()

	if err := srv.Send(probe.startEvent()); err != nil {
		return sendError(err)
	}

	stats, err := probe.sendEchoes(srv)
	if err != nil {
		return err
	}

	return sendError(srv.Send(summaryEvent(stats)))
}
```

### Test names that describe the input (#26)

The quorum test named its cases after the input, so a failure said what was set up but not what went wrong:

```go
{name: "two of three control planes", nodes: []string{"10.5.0.2", "10.5.0.3"}, refuse: "..."},
{name: "workers only", nodes: []string{"10.5.0.5"}},
```

Named after the behaviour, the table reads as the specification of the check, and `go test -run` output tells you which promise broke:

```go
{name: "refuses to reset two of three control planes", nodes: []string{"10.5.0.2", "10.5.0.3"}, refuse: "..."},
{name: "allows resetting a worker", nodes: []string{"10.5.0.5"}},
```

## How the rules are checked

`hack/heimdall/lint-heimdall.sh` runs golangci-lint with [`.golangci-heimdall.yml`](../../.golangci-heimdall.yml) on the packages that hold our files and reports only the findings in our files, so code inherited from Talos is not affected.
It uses the golangci-lint version pinned in `.custom-gcl.yml`.
The `heimdall-lint` workflow runs it on every pull request for the Go files that the pull request adds or changes, and the check must be green before a merge.

```sh
hack/heimdall/lint-heimdall.sh origin/main HEAD   # the files changed on your branch, as CI runs it
hack/heimdall/lint-heimdall.sh --all              # every HeimdallOS file
```

The linter checks only what a program can see.
Every pull request with Go code also gets a review by a maintainer against this page before it is merged, as [ai-assisted-development.md](ai-assisted-development.md#go-code-gets-a-maintainer-review-for-readability) describes; agents follow the same rules through the `go-code-style` skill in [HeimdallOS/skills](https://github.com/HeimdallOS/skills).
