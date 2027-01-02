------------------------ MODULE UpgradeImages ------------------------
\* SPDX-License-Identifier: Apache-2.0
\* Copyright The HeimdallOS Authors.
EXTENDS Naturals
CONSTANT Mode
Nodes == 1..2
VARIABLES dry, override, prefetch, configured, plan, index, stage, pulled, changed
vars == <<dry, override, prefetch, configured, plan, index, stage, pulled, changed>>

\* One kubelet per node. A zero value means that the reference is absent.
Init == /\ dry \in BOOLEAN /\ override \in {0, 3} /\ prefetch \in BOOLEAN
        /\ configured \in [Nodes -> 0..2]
        /\ plan = [n \in Nodes |-> 0]
        /\ index = 1 /\ stage = "plan" /\ pulled = {} /\ changed = {}

Resolve(n) == IF override # 0 THEN override
              ELSE IF Mode = "shared" THEN configured[1] ELSE configured[n]

PlanNode == /\ stage = "plan"
            /\ LET repo == Resolve(index) IN
                 /\ plan' = [plan EXCEPT ![index] = repo]
                 /\ stage' = CASE repo = 0 -> "error"
                                  [] index = 1 -> "plan"
                                  [] dry /\ Mode # "dryPull" -> "done"
                                  [] prefetch -> "pull"
                                  [] OTHER -> "apply"
                 /\ pulled' = IF Mode = "early" /\ ~dry /\ prefetch /\ repo # 0
                              THEN pulled \cup {index} ELSE pulled
            /\ index' = IF index = 1 THEN 2 ELSE 1
            /\ UNCHANGED <<dry, override, prefetch, configured, changed>>

ReadError == /\ stage = "plan" /\ stage' = "error"
             /\ UNCHANGED <<dry, override, prefetch, configured, plan, index, pulled, changed>>

Pull == /\ stage = "pull"
        /\ \E n \in Nodes \ pulled : pulled' = pulled \cup {n}
        /\ stage' = IF pulled' = Nodes THEN "apply" ELSE "pull"
        /\ UNCHANGED <<dry, override, prefetch, configured, plan, index, changed>>

Apply == /\ stage = "apply"
         /\ changed' = changed \cup {index}
         /\ stage' = IF index = 1 THEN "apply" ELSE "done"
         /\ index' = index + 1
         /\ UNCHANGED <<dry, override, prefetch, configured, plan, pulled>>

Next == PlanNode \/ ReadError \/ Pull \/ Apply
Spec == Init /\ [][Next]_vars /\ WF_vars(Next)
PlannedBeforeIO == pulled \cup changed # {} => \A n \in Nodes : plan[n] # 0
NodeRepository == \A n \in Nodes : plan[n] # 0 =>
                    plan[n] = (IF override = 0 THEN configured[n] ELSE override)
DryRun == dry => pulled \cup changed = {}
PulledBeforeApply == (prefetch /\ changed # {}) => pulled = Nodes
Result == <>(stage \in {"done", "error"})
=============================================================================
