\* SPDX-License-Identifier: Apache-2.0
\* Copyright The HeimdallOS Authors.
---------------- MODULE UpgradeDuringRotation ----------------
EXTENDS FiniteSets,Naturals
\* pkg/rotate/pki/etcd.patchNode observes health before changing trust.
\* Model one concurrent upgrade of node 1 and one trust restart of node 2.
\* The new root is added without removing the old one.
CONSTANT Mode
Nodes == 1..3
VARIABLES os, ca, up, trusted, issuing
vars == <<os,ca,up,trusted,issuing>>
Init == /\ os = "idle" /\ ca = "idle" /\ up = Nodes
        /\ trusted = {1,3} /\ issuing = FALSE
CheckOS == /\ os = "idle" /\ up = Nodes /\ os' = "checked"
           /\ UNCHANGED <<ca,up,trusted,issuing>>
CheckCA == /\ ca = "idle" /\ up = Nodes /\ ca' = "checked"
           /\ UNCHANGED <<os,up,trusted,issuing>>
Upgrade == /\ os = "checked" /\ (up = Nodes \/ Mode = "separate")
           /\ os' = "boot" /\ up' = up \ {1} /\ UNCHANGED <<ca,trusted,issuing>>
Ready == /\ os = "boot" /\ os' = "ready"
         /\ trusted' = IF Mode = "staged" THEN trusted \ {1} ELSE trusted
         /\ UNCHANGED <<ca,up,issuing>>
Rejoin == /\ os = "ready" /\ os' = "done" /\ up' = up \cup {1}
          /\ UNCHANGED <<ca,trusted,issuing>>
Restart == /\ ca = "checked"
           /\ (up = Nodes \/ Mode = "separate" \/ (Mode = "early" /\ os = "ready"))
           /\ ca' = "boot" /\ up' = up \ {2} /\ UNCHANGED <<os,trusted,issuing>>
Accept == /\ ca = "boot" /\ ca' = "done" /\ trusted' = trusted \cup {2}
          /\ up' = up \cup {2} /\ UNCHANGED <<os,issuing>>
Switch == /\ ~issuing /\ trusted = Nodes /\ up = Nodes /\ issuing' = TRUE
          /\ UNCHANGED <<os,ca,up,trusted>>
Next == CheckOS \/ CheckCA \/ Upgrade \/ Ready \/ Rejoin \/ Restart \/ Accept \/ Switch
SafeAvailability == /\ Cardinality(up) >= 2 /\ (issuing => up \subseteq trusted)
============================
