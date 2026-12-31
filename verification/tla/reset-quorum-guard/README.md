<!--
SPDX-License-Identifier: Apache-2.0
Copyright The HeimdallOS Authors.
-->

# Model of the reset quorum check

`talosctl reset` refuses a reset that would leave etcd without quorum unless the operator passes `--force-quorum-loss`. `ResetQuorumGuard.tla` is a TLA+ model of that check together with what the reset then does to etcd. TLC, the TLA+ model checker, explores every order in which operators run the check, the reset reaches its targets and nodes lose power, and checks the invariant in every state it reaches.

Every node in the model is a control plane node and an etcd member at the start. The model tracks two sets: `members`, the voting members registered in etcd, and `alive`, the nodes whose etcd member runs with its data. etcd has quorum while more than half of the registered members are alive.

| Code | Action in the model |
|---|---|
| `cmd/talosctl/pkg/talos/destructive/facts.go`, `CollectNodeFacts` and the member health probe | `Known`, `Unhealthy` |
| `cmd/talosctl/pkg/talos/destructive/reset.go`, `assessEtcd` and `Refusal` | `Refused`, used by `Check` |
| `cmd/talosctl/cmd/talos/reset_confirm.go`, `confirmReset` | `Check` |
| `internal/app/machined/pkg/runtime/v1alpha1/v1alpha1_sequencer_tasks.go`, `LeaveEtcd`, and the wipe | `ResetNode` |
| a node loses power on its own | `Fail` |

With `--graceful` (the default) a node leaves etcd before it is wiped. etcd refuses to remove a member when the started members left after the removal cannot form a quorum, and the reset of that node then fails before anything is wiped. A node whose etcd does not run has nothing to leave. Without `--graceful` the node is wiped and its member stays registered.

## Invariant

| Invariant | In plain words |
|---|---|
| `NoUnforcedQuorumLoss` | A reset that talosctl lets through without `--force-quorum-loss` never takes the etcd quorum away, unless it resets every node of the cluster. |
| `TypeOK` | Every variable keeps the shape the model expects. |

## Results

Each configuration states in its first comment what it checks and what outcome is expected; `models.json` one directory up lists the same expectations for the CI job. The numbers come from TLC 2.19 (release v1.7.4); every configuration finishes in a few seconds.

| Configuration | What it covers | Expected | Distinct states | Depth |
|---|---|---|---|---|
| `MC.cfg` | three nodes, one operator runs up to three resets in a row, with and without `--graceful`, targeting any set of nodes; one node may lose power, but not during a reset | holds | 2,052 | 15 |
| `MC_five_nodes.cfg` | as `MC.cfg` on five nodes, two power losses | holds | 37,194 | 12 |
| `MC_concurrent_graceful.cfg` | two operators reset at the same time with `--graceful`, a node may lose power at any moment, the check before the fix | holds | 21,088 | 14 |
| `MC_hunt_registered_dead_member.cfg` | the check before the fix, two resets in a row without `--graceful` | violated | | |
| `MC_hunt_concurrent_nongraceful.cfg` | the check after the fix, two operators at the same time without `--graceful` | violated | | |
| `MC_hunt_failure_during_reset.cfg` | the check after the fix, a node loses power between the check and the wipe | violated | | |

The hunting configurations describe the code before a fix or a known limit, and the CI job fails if they stop finding the violation.

## What the model found

- The check counted every registered member as working. After a reset without `--graceful` the member of the wiped node stays registered, so a second such reset of another control plane node of three was allowed and left etcd with one working member of three (HeimdallOS/heimdall#76, fixed: the check now asks every other member's node for its etcd status and counts members whose node does not answer as lost).
- A check in the client cannot see a second `talosctl reset` running at the same time or a node failing between the check and the wipe. With `--graceful` etcd refuses the unsafe member removal, so quorum survives (`MC_concurrent_graceful.cfg`); without `--graceful` it does not (HeimdallOS/heimdall#77, fixed on the node and not in the client: `internal/app/machined/pkg/quorum` counts the members again, and a node which is about to stop says so in etcd).

## What the model leaves out

Learners, workers and forced resets are not modelled; the check ignores learners and workers, and a forced reset is the operator's decision. The member health probe is assumed to be accurate: a member whose node answers is alive. When the member list cannot be read at all, the check warns and lets the reset through; in the model that happens only when every target is already dead, so it cannot take quorum away.

## Running TLC

TLC needs Java 11 or newer and `tla2tools.jar`:

```bash
curl -sSLo tla2tools.jar https://github.com/tlaplus/tlaplus/releases/download/v1.7.4/tla2tools.jar
echo "936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88  tla2tools.jar" | sha256sum -c

# one configuration
cd verification/tla/reset-quorum-guard
java -XX:+UseParallelGC -cp ../../../tla2tools.jar tlc2.TLC -workers auto -deadlock -config MC.cfg ResetQuorumGuard.tla

# every configuration, compared with the expected outcome, with a JSON report
python3 verification/tla/run.py --jar tla2tools.jar --out report.json
```

The `heimdall-verify` workflow runs the second command every week and on pull requests that change `cmd/talosctl/pkg/talos/destructive`, `cmd/talosctl/cmd/talos/reset*.go` or the specifications.

The whole set of six configurations takes about ten seconds.
