\* SPDX-License-Identifier: Apache-2.0
\* Copyright The HeimdallOS Authors.
---------------- MODULE DiscoveryPartition ----------------
EXTENDS Naturals
\* #225. Same name, two incarnations and two observers. The older peer
\* buffers an announcement until healing. A monotonic incarnation is a
\* proposed protocol assumption, not the current affiliate identifier.
CONSTANT Mode
VARIABLES split, visible, high, seen, queued, restarted
vars == <<split,visible,high,seen,queued,restarted>>
Init == /\ split = TRUE /\ visible = 1 /\ high = 1
        /\ seen = FALSE /\ queued = TRUE /\ restarted = FALSE
Replace == /\ ~seen /\ seen' = TRUE /\ visible' = 2 /\ high' = 2
           /\ UNCHANGED <<split,queued,restarted>>
Expire == /\ split /\ visible # 0 /\ visible' = 0
          /\ high' = IF Mode = "expire" THEN 0 ELSE high
          /\ UNCHANGED <<split,seen,queued,restarted>>
Restart == /\ ~restarted /\ restarted' = TRUE /\ visible' = 0
           /\ high' = IF Mode = "forget" THEN 0 ELSE high
           /\ UNCHANGED <<split,seen,queued>>
Heal == /\ split /\ split' = FALSE /\ UNCHANGED <<visible,high,seen,queued,restarted>>
Replay == /\ ~split /\ queued /\ queued' = FALSE
          /\ visible' = IF Mode = "arrival" \/ high <= 1 THEN 1 ELSE visible
          /\ UNCHANGED <<high,split,seen,restarted>>
Refresh == /\ ~split /\ seen /\ visible # 2 /\ visible' = 2 /\ high' = 2
           /\ UNCHANGED <<split,seen,queued,restarted>>
Next == Replace \/ Expire \/ Restart \/ Heal \/ Replay \/ Refresh
NoRegression == seen => visible # 1
============================
