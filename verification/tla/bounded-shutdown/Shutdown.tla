----------------------------- MODULE Shutdown -----------------------------
\* SPDX-License-Identifier: Apache-2.0
\* Copyright The HeimdallOS Authors.
EXTENDS Naturals
CONSTANTS Budget, SyncLimit, Guard
VARIABLES op, phase, timer, age, step, sync, interrupted
vars == <<op, phase, timer, age, step, sync, interrupted>>
Done == {"running", "halt", "reboot"}
End == IF op = "shutdown" THEN "halt" ELSE "reboot"
Limit == Budget \div 5

Init == /\ op \in {"reboot", "shutdown", "upgrade", "reset"}
        /\ phase = "drain" /\ age = 0 /\ step = 0 /\ sync = 0
        /\ timer = (IF op = "reset" THEN "off" ELSE "armed")
        /\ interrupted = FALSE

\* Reset has a limited etcd leave but no global timer. Stop modelling it
\* after leave. A skipped step is a completion at zero elapsed ticks.
Advance == /\ phase \in {"drain", "leave"}
           /\ phase' = (IF op # "reset" THEN "stop"
                        ELSE IF phase = "drain" THEN "leave" ELSE "resetTail")
           /\ step' = 0
           /\ UNCHANGED <<op, age, timer, sync, interrupted>>

Tick == /\ phase \notin Done \cup {"write", "resetTail"}
        /\ timer # "fired"
        /\ IF phase \in {"drain", "leave"}
              THEN step < Limit /\ step' = step + 1
              ELSE step' = step
        /\ age' = age + 1
        /\ timer' = (IF timer = "armed" /\ age' = Budget THEN "fired" ELSE timer)
        /\ UNCHANGED <<op, phase, sync, interrupted>>

\* The fire callback has released its lock while sync is outstanding.
Disarm == /\ op = "upgrade" /\ phase = "stop"
          /\ (~Guard \/ timer # "fired")
          /\ phase' = "write"
          /\ timer' = (IF timer = "fired" THEN timer ELSE "off")
          /\ UNCHANGED <<op, age, step, sync, interrupted>>

\* The installer eventually returns. Re-arming gives a fresh budget.
Installed == /\ phase = "write" /\ timer = "off"
             /\ phase' = "restart" /\ age' = 0 /\ timer' = "armed"
             /\ UNCHANGED <<op, step, sync, interrupted>>

Failure == /\ phase \in {"drain", "stop", "write", "restart"}
           /\ op # "reset" /\ timer # "fired"
           /\ phase' = (IF op = "upgrade" THEN "running" ELSE "stuck")
           /\ timer' = (IF op = "upgrade" THEN "off" ELSE timer)
           /\ UNCHANGED <<op, age, step, sync, interrupted>>

Finish == /\ (timer = "fired" \/ phase = "restart" \/ (phase = "stop" /\ op # "upgrade"))
          /\ phase' = End /\ timer' = "off"
          /\ interrupted' = (phase = "write")
          /\ UNCHANGED <<op, age, step, sync>>

SyncWait == /\ timer = "fired" /\ sync < SyncLimit
            /\ sync' = sync + 1
            /\ UNCHANGED <<op, phase, timer, age, step, interrupted>>

Next == Advance \/ Tick \/ Disarm \/ Installed \/ Failure \/ Finish \/ SyncWait
Spec == Init /\ [][Next]_vars /\ WF_vars(Next)
Terminates == <>(phase \in Done \cup {"resetTail"})
WithinBudget == age + sync <= Budget + SyncLimit
StepBound == step <= Limit
SafeWrite == ~interrupted
=============================================================================
