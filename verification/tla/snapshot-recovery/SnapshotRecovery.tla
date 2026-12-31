\* SPDX-License-Identifier: Apache-2.0
\* Copyright The HeimdallOS Authors.
---------------- MODULE SnapshotRecovery ----------------
EXTENDS Naturals, FiniteSets
\* #166. Both operators request revision 2 for the same recovery epoch.
\* The claim is a design option. Download integrity and freshness differ.
CONSTANT Mode
Ops == {1,2}
VARIABLES phase, revision, claimed, launches, lost
vars == <<phase, revision, claimed, launches, lost>>
Init == /\ phase = [i \in Ops |-> "idle"] /\ revision = [i \in Ops |-> 0]
        /\ claimed = FALSE /\ launches = {} /\ lost = FALSE
Read(i) == /\ phase[i] = "idle" /\ phase' = [phase EXCEPT ![i] = "read"]
           /\ \E r \in 0..2 : revision' = [revision EXCEPT ![i] = r]
           /\ UNCHANGED <<claimed,launches,lost>>
Validate(i) == /\ phase[i] = "read"
               /\ (revision[i] = 2 \/ (Mode = "stale" /\ revision[i] = 1)
                   \/ (Mode = "partial" /\ revision[i] = 0))
               /\ phase' = [phase EXCEPT ![i] = "verified"]
               /\ UNCHANGED <<revision,claimed,launches,lost>>
Bootstrap(i) == /\ phase[i] = "verified" /\ (~claimed \/ Mode = "concurrent")
                /\ claimed' = TRUE /\ launches' = launches \cup {i}
                /\ phase' = [phase EXCEPT ![i] = "sent"]
                /\ UNCHANGED <<revision,lost>>
LoseAck == /\ claimed /\ ~lost /\ lost' = TRUE /\ claimed' = (Mode # "restart")
           /\ UNCHANGED <<phase,revision,launches>>
Next == LoseAck \/ \E i \in Ops : Read(i) \/ Validate(i) \/ Bootstrap(i)
SafeRecovery == /\ Cardinality(launches) <= 1
                /\ \A i \in launches : revision[i] = 2
============================
