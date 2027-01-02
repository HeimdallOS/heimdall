------------------------ MODULE MemberReplacement ------------------------
\* SPDX-License-Identifier: Apache-2.0
\* Copyright The HeimdallOS Authors.
EXTENDS Naturals
CONSTANTS Policy, Restart
VARIABLES old, fresh, owner, created, remaining, selected, published, expired
vars == <<old, fresh, owner, created, remaining, selected, published, expired>>

\* IDs sort independently of incarnation. On a fresh observer the old
\* identity may arrive after the current one or in the same clock tick.
Init == /\ old \in {1, 2} /\ fresh = 3 - old
        /\ owner \in {0, fresh}
        /\ created \in [1..2 -> 1..2]
        /\ (Restart \/ owner = fresh \/ created[old] < created[fresh])
        /\ remaining = {old, fresh}
        /\ selected = 0 /\ published = 0 /\ expired = FALSE

Better(a, b) == IF a = owner \/ b = owner THEN a = owner
                ELSE IF created[a] = created[b] THEN a < b
                ELSE created[a] > created[b]

ReadOne == \E a \in remaining :
             /\ remaining' = remaining \ {a}
             /\ selected' = IF selected = 0 THEN a
                            ELSE IF Policy = "last" \/ Better(a, selected)
                                 THEN a ELSE selected
             /\ UNCHANGED <<old, fresh, owner, created, expired, published>>

Publish == /\ remaining = {} /\ selected # 0
           /\ published' = selected /\ selected' = 0
           /\ UNCHANGED <<old, fresh, owner, created, expired, remaining>>

\* Reconcile again when discovery drops the old identity.
Expire == /\ published # 0 /\ selected = 0 /\ ~expired
          /\ expired' = TRUE /\ remaining' = {fresh}
          /\ UNCHANGED <<old, fresh, owner, created, published, selected>>

Next == ReadOne \/ Publish \/ Expire
Spec == Init /\ [][Next]_vars /\ WF_vars(Next)
Current == published = 0 \/ published = fresh
LocalWins == owner = fresh => Current
TieBreak == (published # 0 /\ owner = 0 /\ ~expired /\ created[old] = created[fresh])
            => published = 1
Converges == <>(expired /\ published = fresh /\ remaining = {} /\ selected = 0)
=============================================================================
