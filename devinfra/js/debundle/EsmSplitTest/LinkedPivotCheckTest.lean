module

import EsmSplit.CoreJS.Transformation.Pivot.LinkedPivotStructure
meta import EsmSplit.CoreJS.Transformation.Pivot.LinkedPivotStructure

open CoreJS CoreJS.LinkedBehavior

private def preparedUnit (id region : Nat) : PreparedUnit :=
  PreparedUnit.ofUnit
    (id, .decl .const "value" (.num 0), { vars := [], this := .obj ⟨region, 0⟩ })

private def reachingPivot := preparedUnit 17 3
private def unrelated := preparedUnit 18 1

-- A head pivot can still need its captured initializer gathered if the
-- candidate skips over its current successor.
#guard (PreparedUnit.selectPivot? [reachingPivot, unrelated] 17 (some 18)).map (·.regions) == some []
#guard (PreparedUnit.selectPivot? [reachingPivot, unrelated] 17 (some 19)).map (·.regions) == some [3]
#guard (PreparedUnit.selectPivot? [unrelated, reachingPivot] 17 none).map (·.regions) == some [3]
#guard (PreparedUnit.selectPivot? [unrelated] 17 none).isNone

private def sameStmt : Stmt := .decl .const "value" (.var "dependency")
private def linkedUnit (id : Nat) (stmt : Stmt := sameStmt) (vars : List (Name × Addr) := [])
    (this : Val := .undef) (home : Option Addr := none) : LinkedUnit :=
  (id, stmt, { vars, this, home })

#guard firstLinkedScheduleDifference [linkedUnit 4, linkedUnit 5] [linkedUnit 5, linkedUnit 4] ==
  some (.unitOrder 0 4 5)

#guard firstLinkedScheduleDifference [linkedUnit 4, linkedUnit 5] [linkedUnit 4] ==
  some (.unitCount 2 1)

#guard firstLinkedScheduleDifference [linkedUnit 4] [linkedUnit 4 (.decl .const "value" (.num 1))] ==
  some (.statement 0 4)

#guard firstLinkedScheduleDifference [linkedUnit 4] [linkedUnit 4 sameStmt [] (.obj ⟨0, 0⟩)] ==
  some (.receiver 0 4)

#guard firstLinkedScheduleDifference [linkedUnit 4] [linkedUnit 4 sameStmt [] .undef (some ⟨0, 1⟩)] ==
  some (.homeObject 0 4)

#guard firstLinkedScheduleDifference
    [linkedUnit 4 sameStmt [("dependency", ⟨0, 0⟩)]]
    [linkedUnit 4 sameStmt [("dependency", ⟨0, 1⟩)]] ==
  some (.scopeBinding 0 4 "dependency")

-- A short exchange reads the first binding even when a later one differs.
-- A larger capture set in the second row still reports the first changed name.
private def shadow (cell : Nat) := linkedUnit 4 sameStmt
  [("dependency", ⟨0, 1⟩), ("dependency", ⟨0, cell⟩)]
private def callRow (cell : Nat) := linkedUnit 5
  (.decl .const "value" (.call (.var "callee") [.var "argument"]))
  [("callee", ⟨0, cell⟩), ("argument", ⟨0, cell⟩)]

#guard firstLinkedScheduleDifference [shadow 2, callRow 3] [shadow 4, callRow 5] ==
  some (.scopeBinding 1 5 "callee")

-- After an agreeing row, a changed receiver precedes both a changed home
-- object and a missing capture; an extra tail row must not mask that mismatch.
#guard firstLinkedScheduleDifference [linkedUnit 4, linkedUnit 5, linkedUnit 6]
    [linkedUnit 4, linkedUnit 5 sameStmt [("dependency", ⟨1, 0⟩)] (.obj ⟨0, 0⟩) (some ⟨0, 1⟩)] ==
  some (.receiver 1 5)

#guard (StructuralRefusal.reason (.linkedSchedule (.scopeBinding 2 7 "captured") "diagnostic")) ==
  "diagnostic"

#guard firstMovedRegionAccess? 3 [reachingPivot] [unrelated] ==
  some (⟨17, .alreadyEvaluated⟩, .captures (.obj ⟨3, 0⟩) (some (.receiver ⟨3, 0⟩)))

#guard firstMovedRegionAccess? 3 [] [reachingPivot] ==
  some (⟨17, .wouldBeCrossed⟩, .captures (.obj ⟨3, 0⟩) (some (.receiver ⟨3, 0⟩)))

#guard movedRegionAccessReason 2 (some ⟨17, .alreadyEvaluated⟩) ==
  "unit 17 has access to the moved region of unit 2; unit 17 is already evaluated in the candidate prefix before unit 2"

#guard movedRegionAccessReason 2 (some ⟨17, .wouldBeCrossed⟩) ==
  "unit 17 has access to the moved region of unit 2; unit 2 would move ahead of unit 17"

-- The crossed unit's receiver points into the pivot's region in both cases. If a heap
-- record also points into the pivot's region, report that exposure first.
private def unindexedRefusal (parent : Option Addr) : Option (RegionWitness × String) := do
  let ready := initialState World.probe 3 []
  let obj : Obj := { proto := none, props := [] }
  let heap := (ready.heap.set! 3 #[obj]).set! 1 #[{ obj with proto := parent }]
  let .error why := checkPivot { ready with heap } (Thunk.mk fun _ => none)
      [] [reachingPivot] (linkedUnit 2) | none
  return (← why.regionWitness?, why.reason)

#guard unindexedRefusal (some ⟨3, 0⟩) ==
  some (⟨.movedAllocation 2 [], .linkedState none⟩, "the linked state already exposes the region of unit 2")

#guard unindexedRefusal none ==
  some (⟨.movedAllocation 2 [], .windowScope ⟨17, .wouldBeCrossed⟩ (.captures (.obj ⟨3, 0⟩) (some (.receiver ⟨3, 0⟩)))⟩,
    "unit 17 has access to the moved region of unit 2; unit 2 would move ahead of unit 17")

-- The crossed statement resolves the same spelling in both schedules. Changing
-- just the address to the pivot's destination must prevent the move.
private def allocated : LinkedUnit :=
  linkedUnit 2 (.decl .const "token" (.regexp ⟨"a", ""⟩)) [("token", ⟨3, 0⟩)]

private def readScope (region : Nat) : PreparedUnit :=
  PreparedUnit.ofUnit (linkedUnit 1 (.expr (.var "ref")) [("ref", ⟨region, 0⟩)])

private def readWindow (region : Nat) :=
  checkPivot (initialState World.probe 3 []) (Thunk.mk fun _ => none) [] [readScope region] allocated

#guard localPivotOk allocated
#guard (readWindow 2).isOk
#guard (match readWindow 3 with
  | .ok _ => none
  | .error why => why.regionWitness?) ==
    some ⟨.movedAllocation 2 [⟨"token", ⟨3, 0⟩⟩], .windowScope ⟨1, .wouldBeCrossed⟩
      (.captures (.cell ⟨3, 0⟩) (some (.binding ⟨"ref", ⟨3, 0⟩⟩)))⟩

public def main : IO Unit := pure ()
