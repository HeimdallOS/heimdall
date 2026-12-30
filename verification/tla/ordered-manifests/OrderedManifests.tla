------------------------ MODULE OrderedManifests ------------------------
\* SPDX-License-Identifier: Apache-2.0
\* Copyright The HeimdallOS Authors.
EXTENDS Naturals
CONSTANTS Mode, Timeout, Pairs
VARIABLES pair, phase, inventory, established, refreshed, elapsed, retries, applied, early, stale
vars == <<pair, phase, inventory, established, refreshed, elapsed, retries, applied, early, stale>>
Init == /\ pair = 1 /\ phase = "definition" /\ inventory = {}
        /\ established = {} /\ refreshed = {} /\ applied = {}
        /\ elapsed = 0 /\ retries = 0 /\ early = FALSE /\ stale = FALSE

\* applyObjects may skip an existing definition. Its inventory entry alone
\* says nothing about whether the API server has established the type.
Definition == /\ phase = "definition"
              /\ inventory' = inventory \cup {pair}
              /\ phase' = IF Mode = "skipRetry" /\ pair \in inventory
                          THEN "dependent" ELSE "wait"
              /\ UNCHANGED <<pair, established, refreshed, elapsed, retries, applied, early, stale>>

Establish == \E d \in inventory \ established :
               /\ established' = established \cup {d}
               /\ UNCHANGED <<pair, phase, inventory, refreshed, elapsed, retries, applied, early, stale>>

Poll == /\ phase = "wait" /\ pair \notin established /\ elapsed < Timeout
        /\ elapsed' = elapsed + 1
        /\ UNCHANGED <<pair, phase, inventory, established, refreshed, retries, applied, early, stale>>

\* An interrupted attempt also returns partial inventory to the caller.
Stop == /\ phase = "wait"
        /\ phase' = IF elapsed = Timeout THEN "timeout" ELSE "interrupted"
        /\ UNCHANGED <<pair, inventory, established, refreshed, elapsed, retries, applied, early, stale>>

Retry == /\ phase \in {"timeout", "interrupted"} /\ retries = 0
         /\ retries' = 1 /\ pair' = 1 /\ phase' = "definition"
         /\ elapsed' = 0 /\ refreshed' = {}
         /\ UNCHANGED <<inventory, established, applied, early, stale>>

Ready == /\ phase = "wait" /\ pair \in established /\ elapsed < Timeout
         /\ refreshed' = IF Mode = "noReset" THEN refreshed ELSE refreshed \cup {pair}
         /\ phase' = "dependent"
         /\ UNCHANGED <<pair, inventory, established, elapsed, retries, applied, early, stale>>

\* Record the attempt even when discovery would reject the request.
Dependent == /\ phase = "dependent"
             /\ early' = (early \/ pair \notin established)
             /\ stale' = (stale \/ pair \notin refreshed)
             /\ applied' = applied \cup {pair}
             /\ phase' = IF pair = Pairs THEN "done" ELSE "definition"
             /\ pair' = pair + 1 /\ elapsed' = 0
             /\ UNCHANGED <<inventory, established, refreshed, retries>>

Next == Definition \/ Establish \/ Poll \/ Stop \/ Retry \/ Ready \/ Dependent
Spec == Init /\ [][Next]_vars /\ WF_vars(Next)
Waited == ~early
Refreshed == ~stale
Ordered == \A d \in applied : 1..d \subseteq applied
BoundedWait == elapsed <= Timeout
Settled == <>(phase = "done" \/ (retries = 1 /\ phase \in {"interrupted", "timeout"}))
=============================================================================
