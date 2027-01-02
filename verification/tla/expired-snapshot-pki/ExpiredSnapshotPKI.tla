\* SPDX-License-Identifier: Apache-2.0
\* Copyright The HeimdallOS Authors.
---------------- MODULE ExpiredSnapshotPKI ----------------
EXTENDS Naturals
\* RestoreSnapshot restores the database. A Kubernetes TLS Secret in
\* that database is distinct from machine PKI. This models a hypothetical
\* workload readiness check. Days are relative to the snapshot date.
CONSTANT Mode
VARIABLES pc, day, local, root, signer, expiry
vars == <<pc,day,local,root,signer,expiry>>
Init == /\ pc = "backup" /\ day = 0 /\ local = 0 /\ root = 1
        /\ signer = 1 /\ expiry = 90
Restore == /\ pc = "backup" /\ pc' = "dbReady"
           /\ day' \in (CASE Mode = "expired" -> {365} [] Mode = "rotated" -> {30}
                          [] Mode = "slow" -> {91} [] OTHER -> {30,91,365})
           /\ root' \in (IF Mode = "rotated" THEN {2} ELSE {1,2})
           /\ local' \in {89,day'} /\ UNCHANGED <<signer,expiry>>
Sync == /\ pc = "dbReady" /\ local # day /\ local' = day
        /\ UNCHANGED <<pc,day,root,signer,expiry>>
Renew == /\ pc = "dbReady" /\ local = day /\ (signer # root \/ expiry < day)
         /\ signer' = root /\ expiry' = day + 90 /\ UNCHANGED <<pc,day,local,root>>
Publish == /\ pc = "dbReady" /\ pc' = "serving"
           /\ CASE Mode = "expired" -> TRUE
                [] Mode = "rotated" -> day <= expiry
                [] Mode = "slow" -> signer = root /\ local <= expiry
                [] OTHER -> local = day /\ signer = root /\ day <= expiry
           /\ UNCHANGED <<day,local,root,signer,expiry>>
Next == Restore \/ Sync \/ Renew \/ Publish
RestoredServiceValid == pc = "serving" => signer = root /\ day <= expiry
============================
