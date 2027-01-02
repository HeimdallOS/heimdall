------------------------ MODULE SnapshotRetention ------------------------
\* SPDX-License-Identifier: Apache-2.0
\* Copyright The HeimdallOS Authors.
EXTENDS Naturals, FiniteSets
CONSTANTS Mode, Keep
Workers == 1..3
Slot == <<1, 1, 2>>
VARIABLES phase, lock, listed, keys, committed, overwrite
vars == <<phase, lock, listed, keys, committed, overwrite>>
Newest(s) == CHOOSE k \in s : \A j \in s : j <= k
Retained(s) == {k \in s : Cardinality({j \in s : j > k}) < Keep}

Init == /\ phase = [i \in Workers |-> "idle"] /\ lock = 0
        /\ listed = [i \in Workers |-> {}]
        /\ keys = {0} /\ committed = {0} /\ overwrite = FALSE

\* A successful TryLock followed by a strongly consistent list.
Start(i) == /\ phase[i] = "idle" /\ lock = 0
            /\ lock' = i /\ listed' = [listed EXCEPT ![i] = keys]
            /\ phase' = [phase EXCEPT ![i] =
                 IF \E k \in keys : k > Slot[i] THEN "skip"
                 ELSE IF Slot[i] \in keys THEN "prune" ELSE "put"]
            /\ UNCHANGED <<keys, committed, overwrite>>

\* Cancellation cannot retract a request already sent to the object store.
LoseLease(i) == /\ lock = i /\ phase[i] = "put"
                /\ lock' = 0
                /\ UNCHANGED <<phase, listed, keys, committed, overwrite>>

Put(i) == /\ phase[i] = "put"
          /\ (Mode = "overwrite" \/ Slot[i] \notin keys)
          /\ overwrite' = (overwrite \/ Slot[i] \in keys)
          /\ committed' = committed \cup {Slot[i]}
          /\ keys' = keys \cup {Slot[i]}
          /\ phase' = [phase EXCEPT ![i] = "prune"]
          /\ UNCHANGED <<listed, lock>>

\* Delete only from the listing owned by this attempt. The faulty mode
\* lets the worker count an upload before the store has accepted it.
Prune(i) == /\ lock = i
            /\ (phase[i] = "prune" \/ (Mode = "early" /\ phase[i] = "put"))
            /\ LET plan == listed[i] \cup {Slot[i]} IN
                 \E k \in (listed[i] \ Retained(plan)) \cap keys :
                     keys' = keys \ {k}
            /\ UNCHANGED <<phase, listed, lock, committed, overwrite>>

\* Completion, upload failure, precondition rejection or partial pruning.
Stop(i) == /\ phase[i] \notin {"idle", "done"}
           /\ phase' = [phase EXCEPT ![i] = "done"]
           /\ lock' = IF lock = i THEN 0 ELSE lock
           /\ UNCHANGED <<listed, keys, committed, overwrite>>

Next == \E i \in Workers : Start(i) \/ Put(i) \/ LoseLease(i) \/ Prune(i) \/ Stop(i)
Spec == Init /\ [][Next]_vars /\ WF_vars(Next)
LatestSurvives == Newest(committed) \in keys
PreserveRecent == Retained(committed) \subseteq keys
NoOverwrite == ~overwrite
Finished == <>(\A i \in Workers : phase[i] = "done")
=============================================================================
