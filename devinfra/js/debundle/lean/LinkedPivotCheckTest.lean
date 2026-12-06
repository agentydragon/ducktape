import EsmSplit.CoreJS.LinkedPivotCheck

open CoreJS CoreJS.LinkedBehavior

private def preparedUnit (id region : Nat) : PreparedUnit :=
  PreparedUnit.ofUnit
    (id, .decl .const "value" (.num 0), { vars := [], this := .obj ⟨region, 0⟩ })

private def reachingPivot := preparedUnit 17 3
private def unrelated := preparedUnit 18 1

#guard firstMovedRegionAccess? 3 [reachingPivot] [unrelated] ==
  some (.alreadyEvaluated, 17)

#guard firstMovedRegionAccess? 3 [] [reachingPivot] ==
  some (.wouldBeCrossed, 17)

#guard movedRegionAccessReason 2 (some (.alreadyEvaluated, 17)) ==
  "unit 17 has access to the moved region of unit 2; unit 17 is already evaluated in the candidate prefix before unit 2"

#guard movedRegionAccessReason 2 (some (.wouldBeCrossed, 17)) ==
  "unit 17 has access to the moved region of unit 2; unit 2 would move ahead of unit 17"

def main : IO Unit := pure ()
