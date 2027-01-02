------------------------ MODULE RebootConfirmation ------------------------
\* SPDX-License-Identifier: Apache-2.0
\* Copyright The HeimdallOS Authors.
EXTENDS Naturals
CONSTANTS Mode
Nodes == {1, 2}
VARIABLES terminal, stage, active, original, shown, pending, target, confirmed, sent, checked, wrongBoot
vars == <<terminal, stage, active, original, shown, pending, target, confirmed, sent, checked, wrongBoot>>

Init == /\ terminal \in BOOLEAN /\ stage = "waiting"
        /\ active = Nodes /\ original = Nodes
        /\ shown = {} /\ pending = {} /\ target = 0 /\ confirmed = FALSE
        /\ sent = {} /\ checked = {} /\ wrongBoot = FALSE

Interrupt == /\ stage \in {"waiting", "warned"}
             /\ stage' = CASE ~terminal \/ active = {} -> "exit"
                              [] stage = "waiting" -> "warned"
                              [] OTHER -> "prompt"
             /\ shown' = IF stage' = "prompt" THEN active ELSE shown
             /\ UNCHANGED <<terminal, active, original, pending, target, confirmed, sent, checked, wrongBoot>>

Answer == /\ stage = "prompt"
          /\ confirmed' \in BOOLEAN
          /\ pending' = IF confirmed' \/ Mode = "ignoreAnswer" THEN shown ELSE {}
          /\ stage' = IF confirmed' \/ Mode = "ignoreAnswer" THEN "choose" ELSE "exit"
          /\ UNCHANGED <<terminal, active, original, shown, target, sent, checked, wrongBoot>>

\* The tracker may lag the physical boot transition.
Reboot == \E n \in original :
            /\ original' = original \ {n}
            /\ UNCHANGED <<terminal, stage, active, shown, pending, target, confirmed, sent, checked, wrongBoot>>

Finish == \E n \in active :
            /\ active' = active \ {n}
            /\ UNCHANGED <<terminal, stage, original, shown, pending, target, confirmed, sent, checked, wrongBoot>>

Choose == /\ stage = "choose"
          /\ \E n \in pending :
               /\ target' = n /\ pending' = pending \ {n}
               /\ stage' = IF n \in active THEN "check" ELSE "choose"
          /\ UNCHANGED <<terminal, active, original, shown, confirmed, sent, checked, wrongBoot>>

\* An unreadable boot ID always aborts this target.
Check == /\ stage = "check"
         /\ \E readable \in BOOLEAN :
              LET match == readable /\ target \in original IN
                /\ checked' = IF match THEN checked \cup {target} ELSE checked
                /\ stage' = IF match \/ Mode = "skipCheck" THEN "rpc" ELSE "choose"
         /\ UNCHANGED <<terminal, active, original, shown, pending, target, confirmed, sent, wrongBoot>>

Deliver == /\ stage = "rpc"
           /\ LET accept == Mode # "serverFence" \/ target \in original IN
               /\ wrongBoot' = (wrongBoot \/ (accept /\ target \notin original))
               /\ sent' = IF accept THEN sent \cup {target} ELSE sent
           /\ stage' = "choose"
           /\ UNCHANGED <<terminal, active, original, shown, pending, target, confirmed, checked>>

Next == Interrupt \/ Answer \/ Reboot \/ Finish \/ Choose \/ Check \/ Deliver
Spec == Init /\ [][Next]_vars
Consent == sent = {} \/ (terminal /\ confirmed /\ sent \subseteq shown)
Verified == sent \subseteq checked
SameBoot == ~wrongBoot
=============================================================================
