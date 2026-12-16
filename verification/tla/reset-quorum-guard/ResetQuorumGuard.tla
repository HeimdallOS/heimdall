\* SPDX-License-Identifier: Apache-2.0
\* Copyright The HeimdallOS Authors.
-------------------------- MODULE ResetQuorumGuard --------------------------
(*****************************************************************************)
(* A model of the etcd quorum check that talosctl reset runs before it      *)
(* wipes control plane nodes, and of what the reset then does to etcd:      *)
(*   cmd/talosctl/pkg/talos/destructive/reset.go  assessEtcd, Refusal        *)
(*   cmd/talosctl/pkg/talos/destructive/facts.go  CollectNodeFacts           *)
(*   cmd/talosctl/cmd/talos/reset_confirm.go      confirmReset               *)
(*   internal/app/machined/.../v1alpha1_sequencer_tasks.go  LeaveEtcd        *)
(*                                                                           *)
(* Every node is a control plane node and an etcd member at the start.      *)
(* Operators run talosctl reset independently: each one reads the facts and *)
(* runs the check, then the reset reaches the targets one by one. The       *)
(* operators never pass --force-quorum-loss: forced resets are out of scope.*)
(*****************************************************************************)
EXTENDS Naturals, FiniteSets

CONSTANTS
    Nodes,          \* control plane nodes, all etcd members initially
    Operators,      \* independent talosctl invocations
    MaxTargets,     \* nodes one invocation may target
    GracefulModes,  \* values of --graceful the operators use
    MaxFailures,    \* nodes that may lose power on their own
    HealthAware,    \* the check discounts members whose node does not answer
    MaxResets,      \* talosctl reset invocations per operator
    StableDuringReset \* no power loss between a check and the end of that reset

Quorum(m) == Cardinality(m) \div 2 + 1

VARIABLES
    members,   \* registered voting etcd members
    alive,     \* nodes whose etcd member runs with its data
    ops,       \* per operator: phase, targets, mode, whether it resets the whole cluster
    failures,  \* power losses so far
    lostBy,    \* ghost: operators whose unforced reset step took the quorum away
    resets     \* invocations per operator so far

vars == <<members, alive, ops, failures, lostBy, resets>>

HasQuorum(m, a) == Cardinality(m \cap a) >= Quorum(m)

Idle == [phase |-> "idle", targets |-> {}, graceful |-> TRUE, whole |-> FALSE]

Init ==
    /\ members = Nodes
    /\ alive = Nodes
    /\ ops = [o \in Operators |-> Idle]
    /\ failures = 0
    /\ lostBy = {}
    /\ resets = [o \in Operators |-> 0]

(* facts.go:85-102 reads the member list from a target whose etcd answers;  *)
(* reset.go:112-119 takes the first list found. Unknown => no refusal       *)
(* (reset.go:180-182), but then every target is dead already.               *)
Known(T) == T \cap alive # {}

(* reset.go:121-139: voting members matched by the targets. With the fix,  *)
(* members whose node does not answer the health probe count as lost.      *)
Targeted(T) == T \cap members
Unhealthy(T) == IF HealthAware THEN (members \ T) \ alive ELSE {}
Remaining(T) == Cardinality(members) - Cardinality(Targeted(T)) - Cardinality(Unhealthy(T))

\* reset.go:161-171: discovery lists every node of the cluster among the targets
WholeCluster(T) == Nodes \subseteq T

\* reset.go:177-200 Refusal
Refused(T) ==
    /\ Known(T)
    /\ Targeted(T) # {}
    /\ LET r == Remaining(T) IN
         /\ ~(r = 0 /\ WholeCluster(T))
         /\ r < Quorum(members)

\* an operator reads the facts and runs the check
Check(o, T, g) ==
    /\ ops[o].phase = "idle"
    /\ resets[o] < MaxResets
    /\ T # {} /\ Cardinality(T) <= MaxTargets
    /\ resets' = [resets EXCEPT ![o] = @ + 1]
    /\ ops' = [ops EXCEPT ![o] =
                 [phase |-> IF Refused(T) THEN "refused" ELSE "resetting",
                  targets |-> T, graceful |-> g,
                  whole |-> WholeCluster(T) /\ Remaining(T) = 0]]
    /\ UNCHANGED <<members, alive, failures, lostBy>>

\* the operator is ready to run talosctl reset again
Again(o) ==
    /\ ops[o].phase \in {"done", "refused"}
    /\ ops' = [ops EXCEPT ![o] = Idle]
    /\ UNCHANGED <<members, alive, failures, lostBy, resets>>

(* The reset reaches target n. With --graceful the node first leaves etcd   *)
(* (LeaveEtcd). A node whose etcd does not run has nothing to leave. etcd   *)
(* refuses a member removal that would leave too few started members for    *)
(* the new quorum (strict reconfiguration check); the reset of that node    *)
(* then fails before anything is wiped. Without --graceful the node is      *)
(* wiped and its member stays registered.                                   *)
ResetNode(o, n) ==
    /\ ops[o].phase = "resetting"
    /\ n \in ops[o].targets
    /\ LET g == ops[o].graceful
           leaveOK == /\ HasQuorum(members, alive)
                      /\ Cardinality((members \ {n}) \cap alive) >= Quorum(members \ {n})
           mustLeave == g /\ n \in alive /\ n \in members
           m2 == IF mustLeave /\ leaveOK THEN members \ {n} ELSE members
           a2 == IF mustLeave /\ ~leaveOK THEN alive ELSE alive \ {n}
           rest == ops[o].targets \ {n}
       IN /\ members' = m2
          /\ alive' = a2
          /\ ops' = [ops EXCEPT ![o].targets = rest,
                                ![o].phase = IF rest = {} THEN "done" ELSE "resetting"]
          /\ lostBy' = IF HasQuorum(members, alive) /\ ~HasQuorum(m2, a2) /\ ~ops[o].whole
                       THEN lostBy \cup {o} ELSE lostBy
    /\ UNCHANGED <<failures, resets>>

\* a node loses power on its own; this is not a reset
Fail(n) ==
    /\ failures < MaxFailures /\ n \in alive
    /\ StableDuringReset => \A o \in Operators : ops[o].phase # "resetting"
    /\ alive' = alive \ {n}
    /\ failures' = failures + 1
    /\ UNCHANGED <<members, ops, lostBy, resets>>

Next ==
    \/ \E o \in Operators, T \in SUBSET Nodes, g \in GracefulModes : Check(o, T, g)
    \/ \E o \in Operators, n \in Nodes : ResetNode(o, n)
    \/ \E o \in Operators : Again(o)
    \/ \E n \in Nodes : Fail(n)

Spec == Init /\ [][Next]_vars

TypeOK ==
    /\ members \subseteq Nodes /\ alive \subseteq Nodes
    /\ lostBy \subseteq Operators

\* A reset that talosctl lets through without --force-quorum-loss never takes
\* the etcd quorum away, unless it resets every node of the cluster.
NoUnforcedQuorumLoss == lostBy = {}
=============================================================================
