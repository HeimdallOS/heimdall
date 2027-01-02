\* SPDX-License-Identifier: Apache-2.0
\* Copyright The HeimdallOS Authors.
---------------- MODULE RollingQuorum ----------------
EXTENDS FiniteSets, Naturals
\* Design for #135 and #77. Two operators each interrupt one different
\* voter in a three-voter cluster. No external power loss or membership change.
Ops == {1,2}
CONSTANT Mode
VARIABLES phase, slots, voters, restarted
vars == <<phase,slots,voters,restarted>>
Init == /\ phase = [i \in Ops |-> "idle"] /\ slots = {}
        /\ voters = {1,2,3} /\ restarted = FALSE
Observe(i) == /\ phase[i] = "idle" /\ Cardinality(voters) = 3
              /\ phase' = [phase EXCEPT ![i] = "checked"]
              /\ UNCHANGED <<slots,voters,restarted>>
Interrupt(i) == /\ phase[i] = "checked" /\ (slots = {} \/ Mode = "stale")
                /\ slots' = slots \cup {i} /\ voters' = voters \ {i}
                /\ phase' = [phase EXCEPT ![i] = "down"] /\ UNCHANGED restarted
Ready(i) == /\ phase[i] = "down"
            /\ phase' = [phase EXCEPT ![i] = "ready"]
            /\ slots' = IF Mode = "ready" THEN slots \ {i} ELSE slots
            /\ UNCHANGED <<voters,restarted>>
Rejoin(i) == /\ phase[i] = "ready" /\ voters' = voters \cup {i}
             /\ slots' = slots \ {i} /\ phase' = [phase EXCEPT ![i] = "done"]
             /\ UNCHANGED restarted
Restart == /\ ~restarted /\ restarted' = TRUE
           /\ slots' = IF Mode = "restart" THEN {} ELSE slots
           /\ UNCHANGED <<voters,phase>>
Next == Restart \/ \E i \in Ops : Observe(i) \/ Interrupt(i) \/ Ready(i) \/ Rejoin(i)
Quorum == Cardinality(voters) >= 2
============================
