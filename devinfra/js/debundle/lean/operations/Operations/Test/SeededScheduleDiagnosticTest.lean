module

import Operations.SeededSchedule

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

-- Pin the first declaration of dest. Swapping its two later writes preserves
-- the linked address. The last row can still read a different live producer.
private def program (flipped redirected : Bool) : Program :=
  let init : Module := ⟨"init", [], [(7, .decl .const "other" (.bool true)),
    (4, .decl .const "seed" (.bool true))], [("seed", "seed"), ("other", "other")]⟩
  let writes := (if flipped then [10, 16, 13] else [10, 13, 16]).map fun id =>
    (id, Stmt.decl .var "dest" (.var "s"))
  let last := if redirected then "other" else "seed"
  let entry : Module := ⟨"entry", [⟨"init", [("seed", "s"), (last, "last")]⟩],
    writes ++ [(19, .decl .var "tail" (.var "last"))], []⟩
  ⟨"entry", [entry, init]⟩

public def main : IO Unit := do
  for redirected in [false, true] do
    for flipped in [false, true] do
      let pair ← IO.ofExcept (checkProbePair (program false redirected) (program flipped redirected))
      let got := match SeededSchedule.certifyPair pair [7] 4 with
        | .ok _ => "accepted"
        | .error reason => reason
      let want := if redirected then "expected copies of the producer"
        else if flipped then "conflicting copy schedule" else "accepted"
      unless got == want do
        throw (IO.userError s!"redirected={redirected}, flipped={flipped}: expected {want}, got {got}")
