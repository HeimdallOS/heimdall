\* SPDX-License-Identifier: Apache-2.0
\* Copyright The HeimdallOS Authors.
---------------- MODULE BootFallback ----------------
EXTENDS Naturals
\* #164 design. The previous slot remains bootable. Each persistent
\* metadata write is atomic. Attempts counts actual candidate launches.
CONSTANT Mode
VARIABLES pc, left, attempts, checks
vars == <<pc,left,attempts,checks>>
Init == /\ pc = "select" /\ left = 2 /\ attempts = 0 /\ checks = {}
Select == /\ pc = "select" /\ UNCHANGED <<attempts,checks>>
          /\ pc' = IF left = 0 THEN "previous" ELSE "launch"
          /\ left' = IF left = 0 \/ Mode = "late" THEN left ELSE left - 1
Launch == /\ pc = "launch" /\ attempts < 3 /\ attempts' = attempts + 1
          /\ pc' = "kernel" /\ UNCHANGED <<left,checks>>
Start == /\ pc = "kernel" /\ pc' = "userspace"
         /\ left' = IF Mode = "late" THEN left - 1 ELSE left
         /\ UNCHANGED <<attempts,checks>>
Required == {"services","api","etcd"}
Check == /\ pc = "userspace" /\ \E c \in Required \ checks : checks' = checks \cup {c}
         /\ UNCHANGED <<pc,left,attempts>>
Accept == /\ pc = "userspace" /\ (checks = Required \/ (Mode = "partial" /\ "services" \in checks))
          /\ pc' = "good" /\ UNCHANGED <<left,attempts,checks>>
PowerLoss == /\ pc \in {"launch","kernel","userspace"}
             /\ pc' = "select" /\ checks' = {} /\ UNCHANGED attempts
             /\ left' = IF Mode = "volatile" THEN 2 ELSE left
Next == Select \/ Launch \/ Start \/ Check \/ Accept \/ PowerLoss
SafeBoot == /\ attempts <= 2 /\ (pc = "good" => checks = Required)
            /\ (pc = "previous" => left = 0)
============================
