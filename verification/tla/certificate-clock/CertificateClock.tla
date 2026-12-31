\* SPDX-License-Identifier: Apache-2.0
\* Copyright The HeimdallOS Authors.
---------------- MODULE CertificateClock ----------------
EXTENDS Naturals
\* nodeapi/credentials.go. Days stand for wall time. The CA is valid
\* throughout. Issuance succeeds with NotBefore equal to the local day.
CONSTANT Mode
VARIABLES day, ca, issuer, start, served
vars == <<day,ca,issuer,start,served>>
Init == /\ day = 2 /\ ca = 1 /\ issuer = 1 /\ start = 2 /\ served = FALSE
Adjust == /\ day' \in {1,2,61,62,93} /\ served' = FALSE
          /\ UNCHANGED <<ca,issuer,start>>
Rotate == /\ ca = 1 /\ ca' = 2 /\ served' = FALSE
          /\ UNCHANGED <<day,issuer,start>>
Lookup == /\ ~served /\ served' = TRUE /\ UNCHANGED <<day,ca>>
          /\ IF (ca = issuer \/ Mode = "issuer") /\ day + 30 < start + 90
                /\ (Mode = "expiry" \/ day >= start)
             THEN UNCHANGED <<issuer,start>>
             ELSE issuer' = ca /\ start' = day
Next == Adjust \/ Rotate \/ Lookup
Usable == served => (issuer = ca /\ start <= day /\ day + 30 < start + 90)
============================
