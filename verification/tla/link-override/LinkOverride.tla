\* SPDX-License-Identifier: Apache-2.0
\* Copyright The HeimdallOS Authors.
---------------- MODULE LinkOverride ----------------
\* LinkMergeController sorts layers before LinkSpecSpec.Merge.
\* A platform default supplies Up, a DHCP layer can supply just an MTU.
\* Check each completed reconciliation, allowing changes to coalesce.
CONSTANT Mode
VARIABLES dhcp, down, dirty, up
vars == <<dhcp,down,dirty,up>>
Init == /\ dhcp = TRUE /\ down = FALSE /\ dirty = TRUE /\ up = TRUE
ToggleDHCP == /\ dhcp' = ~dhcp /\ dirty' = TRUE /\ UNCHANGED <<down,up>>
ToggleOverride == /\ down' = ~down /\ dirty' = TRUE /\ UNCHANGED <<dhcp,up>>
Reconcile == /\ dirty /\ dirty' = FALSE /\ UNCHANGED <<dhcp,down>>
             /\ LET lower == IF Mode = "every" THEN dhcp ELSE TRUE
                IN up' = CASE down /\ Mode # "nonzero" -> FALSE
                           [] Mode = "sticky" /\ ~up /\ ~down -> up
                           [] OTHER -> lower
Next == ToggleDHCP \/ ToggleOverride \/ Reconcile
Converged == ~dirty => up = ~down
============================
