\* SPDX-License-Identifier: Apache-2.0
\* Copyright The HeimdallOS Authors.
---------------- MODULE ClockSkewCluster ----------------
EXTENDS Integers
\* A certificate starts when it is issued, without the allowance for slow clocks
\* that HeimdallOS/heimdall#265 asks for. Model fresh TLS connections
\* in a single minute with a root valid throughout and no leaf expiry.
CONSTANT Mode
Nodes == 1..3
Skew == CASE Mode = "minutes" -> 5 [] Mode = "hour" -> 60 [] OTHER -> 1440
VARIABLES clock, issued, start
vars == <<clock,issued,start>>
Init == /\ clock \in [Nodes -> {-Skew,0,Skew}]
        /\ issued = {} /\ start = [i \in Nodes |-> 0]
Correct(i) == /\ clock[i] # 0 /\ clock' = [clock EXCEPT ![i] = 0]
              /\ UNCHANGED <<issued,start>>
Issue(i) == /\ i \notin issued
            /\ (Mode # "fixed" \/ (\A j \in Nodes : clock[j] = 0))
            /\ issued' = issued \cup {i}
            /\ start' = [start EXCEPT ![i] = clock[i]] /\ UNCHANGED clock
Next == \E i \in Nodes : Correct(i) \/ Issue(i)
MutualValidity == (issued = Nodes /\ (Mode # "day" \/ (\A n \in Nodes : clock[n] = 0))) =>
                  (\A i,j \in Nodes : i # j => start[i] <= clock[j])
============================
