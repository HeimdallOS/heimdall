\* SPDX-License-Identifier: Apache-2.0
\* Copyright The HeimdallOS Authors.
---------------- MODULE RotationRollback ----------------
\* Three voters. A fresh handshake uses the actual certificate, which
\* can lag the configured issuer. A rollback of OS files alone is safe.
\* Restoring a machine configuration is a separate hypothetical policy.
CONSTANT Mode
Nodes == {1,2,3}
VARIABLES trustNew, issueNew, leafNew, removed, rolled
vars == <<trustNew,issueNew,leafNew,removed,rolled>>
Init == /\ trustNew = {} /\ issueNew = {} /\ leafNew = {}
        /\ removed = {} /\ rolled = FALSE
Add(i) == /\ i \notin trustNew /\ trustNew' = trustNew \cup {i}
          /\ UNCHANGED <<issueNew,leafNew,removed,rolled>>
Issue(i) == /\ i \notin issueNew /\ i \in trustNew
            /\ (trustNew = Nodes \/ Mode = "early")
            /\ issueNew' = issueNew \cup {i}
            /\ UNCHANGED <<trustNew,leafNew,removed,rolled>>
Refresh(i) == /\ i \in issueNew \ leafNew /\ leafNew' = leafNew \cup {i}
              /\ UNCHANGED <<trustNew,issueNew,removed,rolled>>
Retire(i) == /\ i \notin removed /\ issueNew = Nodes
             /\ (leafNew = Nodes \/ Mode = "lag") /\ removed' = removed \cup {i}
             /\ UNCHANGED <<trustNew,issueNew,leafNew,rolled>>
Rollback(i) == /\ ~rolled /\ rolled' = TRUE /\ i \in leafNew
               /\ LET undo == IF Mode = "restore" THEN {i} ELSE {}
                  IN /\ trustNew' = trustNew \ undo /\ issueNew' = issueNew \ undo
                     /\ leafNew' = leafNew \ undo /\ removed' = removed \ undo
Next == \E i \in Nodes : Add(i) \/ Issue(i) \/ Refresh(i) \/ Retire(i) \/ Rollback(i)
MutualTrust == \A i,j \in Nodes : i # j =>
               IF i \in leafNew THEN j \in trustNew ELSE j \notin removed
============================
