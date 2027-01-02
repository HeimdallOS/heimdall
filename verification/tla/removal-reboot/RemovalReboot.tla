\* SPDX-License-Identifier: Apache-2.0
\* Copyright The HeimdallOS Authors.
---------------- MODULE RemovalReboot ----------------
\* A timed-out MemberRemove is still in transit when the machine reboots. The
\* reboot loses the leave request, because resources live in memory. etcd can
\* also be unhealthy without a removal, or be left out of a restored cluster.
CONSTANT Policy
VARIABLES request, present, inFlight, healthy, quorum, checked, reported, data, asked, answer
vars == <<request,present,inFlight,healthy,quorum,checked,reported,data,asked,answer>>
Init == /\ request = TRUE /\ present = TRUE /\ inFlight = TRUE /\ healthy = TRUE
        /\ quorum = TRUE /\ checked = FALSE /\ reported = FALSE /\ data = TRUE
        /\ asked = FALSE /\ answer = "none"
Reboot == /\ request /\ request' = FALSE
          /\ UNCHANGED <<present,inFlight,healthy,quorum,checked,reported,data,asked,answer>>
\* The old request is delivered, or the cluster is restored without this member.
Removed == /\ ~request /\ present /\ quorum
           /\ present' = FALSE /\ inFlight' = FALSE /\ healthy' = FALSE /\ checked' = FALSE
           /\ UNCHANGED <<request,quorum,reported,data,asked,answer>>
Dropped == /\ inFlight /\ inFlight' = FALSE
           /\ UNCHANGED <<request,present,healthy,quorum,checked,reported,data,asked,answer>>
QuorumLost == /\ quorum /\ quorum' = FALSE /\ healthy' = FALSE /\ checked' = FALSE
              /\ UNCHANGED <<request,present,inFlight,reported,data,asked,answer>>
QuorumBack == /\ ~quorum /\ quorum' = TRUE /\ healthy' = present /\ checked' = FALSE
              /\ UNCHANGED <<request,present,inFlight,reported,data,asked,answer>>
Check == /\ ~request /\ ~asked /\ ~healthy /\ (quorum \/ Policy = "guess")
         /\ checked' = TRUE
         /\ reported' = (Policy # "silent" /\ (~present \/ ~quorum))
         /\ data' = (data /\ ~(Policy = "wipe" /\ ~present))
         /\ UNCHANGED <<request,present,inFlight,healthy,quorum,asked,answer>>
\* The operator follows the report. etcd tells the member ID only while it runs.
Leave == /\ reported /\ quorum /\ ~asked /\ asked' = TRUE
         /\ answer' = IF Policy = "liveID" /\ ~healthy THEN "unknown ID" ELSE "left"
         /\ data' = (data /\ answer' # "left")
         /\ UNCHANGED <<request,present,inFlight,healthy,quorum,checked,reported>>
Next == Reboot \/ Removed \/ Dropped \/ QuorumLost \/ QuorumBack \/ Check \/ Leave
RemovalReported == (checked /\ ~present) => reported
ReportIsTrue == reported => ~present
DataKeptUntilAsked == ~data => asked
LeaveWorks == asked => answer = "left"
============================
