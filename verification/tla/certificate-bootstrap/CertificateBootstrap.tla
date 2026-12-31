\* SPDX-License-Identifier: Apache-2.0
\* Copyright The HeimdallOS Authors.
---------------- MODULE CertificateBootstrap ----------------
EXTENDS Naturals
\* sync.go unblocks boot on timeout. Model one backward adjustment and
\* an etcd controller that reconciles on changes to time.Status. The CA
\* remains valid. No unrelated input change forces a refresh.
CONSTANT Mode
Offset == IF Mode = "sticky" THEN 5 ELSE 15
VARIABLES fallback, synced, pending, start, now
vars == <<fallback,synced,pending,start,now>>
Init == /\  fallback = FALSE /\ synced = FALSE /\ pending = FALSE /\ start = 0
        /\ now \in {Offset,60}
Timeout == /\ ~synced /\ ~fallback /\ fallback' = TRUE
           /\ pending' = TRUE /\ UNCHANGED <<synced,start,now>>
FirstSync == /\ ~synced /\ synced' = TRUE /\ now' = 0
             /\ pending' = (pending \/ ~fallback \/ now > 15 \/ Mode = "fixed")
             /\ UNCHANGED <<fallback,start>>
Reconcile == /\ pending /\ pending' = FALSE /\ start' = now
             /\ UNCHANGED <<fallback,synced,now>>
Next == Timeout \/ FirstSync \/ Reconcile
FreshAfterSync == (synced /\ ~pending) => start <= now
============================
