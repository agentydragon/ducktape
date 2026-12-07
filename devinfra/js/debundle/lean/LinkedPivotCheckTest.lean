import EsmSplit.CoreJS.LinkedPivotCheck

open CoreJS CoreJS.LinkedBehavior

private def preparedUnit (id region : Nat) : PreparedUnit :=
  PreparedUnit.ofUnit
    (id, .decl .const "value" (.num 0), { vars := [], this := .obj ⟨region, 0⟩ })

private def reachingPivot := preparedUnit 17 3
private def unrelated := preparedUnit 18 1

#guard firstMovedRegionAccess? 3 [reachingPivot] [unrelated] ==
  some (⟨17, .alreadyEvaluated⟩, .captures (.obj ⟨3, 0⟩) (some (.receiver ⟨3, 0⟩)))

#guard firstMovedRegionAccess? 3 [] [reachingPivot] ==
  some (⟨17, .wouldBeCrossed⟩, .captures (.obj ⟨3, 0⟩) (some (.receiver ⟨3, 0⟩)))

#guard movedRegionAccessReason 2 (some ⟨17, .alreadyEvaluated⟩) ==
  "unit 17 has access to the moved region of unit 2; unit 17 is already evaluated in the candidate prefix before unit 2"

#guard movedRegionAccessReason 2 (some ⟨17, .wouldBeCrossed⟩) ==
  "unit 17 has access to the moved region of unit 2; unit 2 would move ahead of unit 17"

def main : IO Unit := pure ()
