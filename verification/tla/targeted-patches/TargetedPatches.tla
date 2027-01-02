------------------------ MODULE TargetedPatches ------------------------
\* SPDX-License-Identifier: Apache-2.0
\* Copyright The HeimdallOS Authors.
EXTENDS Naturals, Sequences, FiniteSets
CONSTANT Mode
Docs == 1..3
Kind == <<"link", "other", "link">>
Name == <<"a", "a", "b">>
Base == << <<1>>, <<2>>, <<3>> >>
VARIABLES wanted, named, replacement, valid, cursor, chosen, phase, work, output
vars == <<wanted, named, replacement, valid, cursor, chosen, phase, work, output>>

Init == /\ wanted \in {"link", "other"} /\ named \in {"", "a", "b", "missing"}
        /\ replacement \in {<<>>, <<4>>} /\ valid \in BOOLEAN
        /\ cursor = 1 /\ chosen = 0 /\ phase = "scan"
        /\ work = Base /\ output = <<>>

Matches == {i \in Docs : Kind[i] = wanted /\ (named = "" \/ Name[i] = named)}
Match(i) == Kind[i] = wanted /\ (named = "" \/ Name[i] = named \/ Mode = "ignoreName")

Scan == /\ phase = "scan" /\ cursor \in Docs
        /\ LET hit == Match(cursor) IN
              /\ chosen' = IF hit /\ chosen = 0 THEN cursor ELSE chosen
              /\ phase' = IF hit /\ chosen # 0 /\ Mode # "first" THEN "reject" ELSE "scan"
        /\ cursor' = cursor + 1
        /\ UNCHANGED <<wanted, named, replacement, valid, work, output>>

SelectDoc == /\ phase = "scan" /\ cursor = 4
             /\ phase' = IF chosen = 0 THEN "reject" ELSE "edit"
             /\ UNCHANGED <<wanted, named, replacement, valid, cursor, chosen, work, output>>

\* Model two JSON Patch operations on the selected list. The second can fail
\* a precondition after the first has modified the private working value.
Edit == /\ phase = "edit"
        /\ work' = [work EXCEPT ![chosen] =
                       IF Mode = "append" THEN @ \o replacement ELSE replacement]
        /\ phase' = "test"
        /\ UNCHANGED <<wanted, named, replacement, valid, cursor, chosen, output>>

TestOp == /\ phase = "test"
          /\ phase' = IF valid THEN "success" ELSE "reject"
          /\ output' = IF valid \/ Mode = "partial" THEN work ELSE <<>>
          /\ UNCHANGED <<wanted, named, replacement, valid, cursor, chosen, work>>

Next == Scan \/ SelectDoc \/ Edit \/ TestOp
Spec == Init /\ [][Next]_vars /\ WF_vars(Next)
Unique == phase = "success" => Matches = {chosen}
NoPartial == phase = "reject" => output = <<>>
ExactList == phase = "success" => output[chosen] = replacement
Isolated == phase = "success" => \A i \in Docs \ Matches : output[i] = Base[i]
Complete == phase \in {"reject", "success"} =>
            ((phase = "success") <=> (valid /\ Cardinality(Matches) = 1))
Returns == <>(phase \in {"reject", "success"})
=============================================================================
