\* SPDX-License-Identifier: Apache-2.0
\* Copyright The HeimdallOS Authors.
---------------- MODULE MetaPartitionCrash ----------------
\* One tag in both ADV regions, read primary first. Each region write
\* is assumed atomic. No claim about torn sectors or a lost fsync.
CONSTANT Mode
VARIABLES pc, primary, legacy, recovered
vars == <<pc,primary,legacy,recovered>>
Init == /\ pc = "delete" /\ primary = TRUE /\ legacy = TRUE /\ recovered = "none"
First == /\ pc = "delete" /\ pc' = "between"
         /\ \/ /\ Mode \in {"primary","shadow","unordered"}
               /\ primary' = FALSE /\ UNCHANGED legacy
            \/ /\ Mode \in {"fixed","unordered"}
               /\ legacy' = FALSE /\ UNCHANGED primary
         /\ UNCHANGED recovered
Finish == /\ pc = "between" /\ pc' = "synced" /\ primary' = FALSE
          /\ legacy' = (Mode = "shadow") /\ UNCHANGED recovered
Restart == /\ pc # "read" /\ (Mode # "shadow" \/ pc = "synced")
           /\ pc' = "read" /\ UNCHANGED <<primary,legacy>>
           /\ recovered' = IF primary THEN "current" ELSE IF legacy THEN "obsolete" ELSE "none"
Next == First \/ Finish \/ Restart
NoResurrection == recovered # "obsolete"
============================
