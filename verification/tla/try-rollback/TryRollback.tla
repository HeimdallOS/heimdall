\* SPDX-License-Identifier: Apache-2.0
\* Copyright The HeimdallOS Authors.
---------------- MODULE TryRollback ----------------
EXTENDS Naturals
CONSTANT Mode
VARIABLES pc, active, saved, timer, now
vars == <<pc, active, saved, timer, now>>
Init == /\ pc = "write" /\ active = "base" /\ saved = "base"
        /\ timer = IF Mode = "early" THEN 1 ELSE 0
        /\ now = 0
\* Time advances in units of one trial timeout. Expiry includes a successful
\* restore. The clock stops at the second deadline.
Tick == /\ now < 2 /\ now' = now + 1
        /\ IF timer = now' THEN active' = "base" /\ timer' = 0
           ELSE UNCHANGED <<active,timer>>
        /\ UNCHANGED <<pc,saved>>
Write == /\ pc = "write" /\ (now = 0 \/ Mode = "early")
         /\ active' = "trial" /\ pc' = "follow"
         /\ timer' = IF Mode = "early" THEN timer ELSE 1
         /\ UNCHANGED <<saved,now>>
Follow == /\ pc = "follow" /\ now = 0
          /\ \E op \in {"stage","persist","extend","commit","stack"} :
              /\ saved' = IF op \in {"stage","commit"} THEN "next" ELSE saved
              /\ active' = IF op \in {"commit","stack"} THEN "next" ELSE active
              /\ timer' = CASE op = "commit" \/ (op = Mode /\ op \in {"stage","persist"}) -> 0
                             [] op = "stack" \/ (op = "extend" /\ Mode = op) -> 2
                             [] OTHER -> timer
              /\ pc' = op
          /\ UNCHANGED now
Next == Tick \/ Write \/ Follow
TrialBounded == /\ (now >= 1 => active # "trial")
                /\ (pc = "stack" /\ now = 2 => active = "base")
                /\ (pc = "commit" => active = "next")
                /\ (pc = "stage" => saved = "next")
============================
