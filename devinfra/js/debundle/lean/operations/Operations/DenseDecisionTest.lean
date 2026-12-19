module

import Operations.DenseDecision
import EsmSplit.CoreJS.LinkedPivotCertificate

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def program (rows : List (Nat × Stmt)) : Program :=
  ⟨"main", [⟨"main", [], rows, []⟩]⟩

private def check (src dst : List (Nat × Stmt)) (expected : Bool)
    (projection : Option Bool := none) (positions : Option (List Nat) := none) : IO Unit := do
  let pair ← IO.ofExcept (checkProbePair (program src) (program dst))
  let rows := OrderedMachine.scheduleRows pair
  let work := MachineFamily.prepare pair rows
  let script := ExchangeScript.scriptFor rows.before.units rows.after.units
  if let some proposed := positions then
    unless script == some proposed do throw (IO.userError "unexpected rotation script")
  let ps := [HostPromise.nativeArrayIteration]
  -- Supply only the export and emptiness boundary. A changed tail must
  -- reach the joint suffix check rather than failing in test setup.
  let .isTrue exported := (inferInstance : Decidable (exportsMatchFrom pair.before pair.after = true))
    | throw (IO.userError "changed exports")
  let .isTrue empty := (inferInstance : Decidable (rows.before.full.isEmpty = rows.after.full.isEmpty))
    | throw (IO.userError "changed emptiness")
  have boundary : MachineFamily.Boundary pair :=
    ⟨pair.sameExports exported, by rwa [rows.before.all_eq, rows.after.all_eq]⟩
  let result := DenseDecision.joint? ps work script boundary
  unless result.isSome == expected do throw (IO.userError "wrong dense decision")
  if expected || projection.isSome then
    let some ⟨ready⟩ := work.initial | throw (IO.userError "missing common state")
    unless (checkDenseExchange? ps pair.before pair.after ready script).isSome == projection.getD true do
      throw (IO.userError "unexpected result from original projection")
    unless (MachineFamily.checkPair work ps).isOk do
      throw (IO.userError "missing machine checkpoint")
  if let some (machine, _) := result then
    have _checkpoint := machine.before
    have _allBudgets := machine.run
    if let some proposed := positions then
      if (DenseDecision.joint? ps work (some proposed.reverse) boundary).isSome ||
          (DenseDecision.joint? ps work (some proposed.dropLast) boundary).isSome then
        throw (IO.userError "accepted the opposite rotation script")
    if (DenseDecision.joint? [] work script boundary).isSome ||
        (DenseDecision.joint? ps work (some [0]) boundary).isSome then
      throw (IO.userError "accepted without native iteration or at the wrong position")

public def main : IO Unit := do
  let table := (0, Stmt.decl .const "table" (.arr [.str "a", .str "b"]))
  let empty := (0, Stmt.decl .const "table" (.arr []))
  let marker := (1, Stmt.decl .const "marker" (.num 7))
  let discarded := (1, Stmt.expr (.arr [.str "keep"]))
  let copy := (2, Stmt.decl .const "copy" (.arr [.spreadArg (.var "table")]))
  let long := (0, Stmt.decl .const "table" (.arr (List.replicate 8 (.str "item"))))
  for producer in [empty, table, long] do
    for peer in [marker, discarded] do
      check [producer, peer, copy] [producer, copy, peer] true
      check [producer, copy, peer] [producer, peer, copy] true
  check [table, copy, marker] [copy, table, marker] false
  let twin := (3, Stmt.decl .const "twin" (.arr [.str "a", .str "b"]))
  let changed := (2, Stmt.decl .const "copy" (.arr [.spreadArg (.var "twin")]))
  let other := (3, Stmt.decl .const "twin" (.arr [.str "b", .str "a"]))
  check [table, other, marker, copy] [table, other, changed, marker] false
  let inert := (3, Stmt.varDecl "unused")
  check [inert, table, marker, copy] [inert, table, copy, marker] false
  check [table, marker, copy, twin] [table, copy, marker, twin] true
  check [table, copy, marker, twin] [table, marker, copy, twin] true
  let drain := (6, Stmt.expr (.arr [.spreadArg (.var "table")]))
  for producer in [table, long] do
    check [producer, drain, marker, copy] [producer, drain, copy, marker] true
    check [producer, drain, copy, marker] [producer, drain, marker, copy] true
  check [drain, table, marker, copy] [drain, table, copy, marker] false
  check [table, drain, copy] [table, copy, drain] false (some false)
  let redirectedDrain := (6, Stmt.expr (.arr [.spreadArg (.var "twin")]))
  check [table, twin, drain, marker, copy] [table, twin, redirectedDrain, copy, marker] false
  let different := (3, Stmt.decl .const "twin" (.arr [.str "different"]))
  check [table, marker, copy, twin] [table, copy, marker, different] false
  let combined := (2, Stmt.decl .const "copy" (.arr [.spreadArg (.var "table"), .spreadArg (.var "twin")]))
  let prefixed := (2, Stmt.decl .const "copy" (.arr [.str "date:", .spreadArg (.var "table")]))
  for row in [combined, prefixed] do
    check [table, twin, marker, row] [table, twin, row, marker] true
    check [table, twin, row, marker] [table, twin, marker, row] true
  -- Equal contents do not make the supplier interchangeable.
  let redirected := (2, Stmt.decl .const "copy" (.arr [.spreadArg (.var "table"), .spreadArg (.var "table")]))
  check [table, twin, marker, combined] [table, twin, redirected, marker] false
  -- Building the long table costs more than the exchange. Isolate the
  -- reached rows so the second iterator has to set the machine cutoff.
  let ten := (3, Stmt.decl .const "twin" (.arr (List.replicate 10 (.str "t"))))
  check [table, ten, marker, combined] [table, ten, combined, marker] true
  let p := program [table, ten, marker, combined]
  let .ok linked s := link p (initialState World.probe p.regions []) | throw (IO.userError "missing link")
  let [a,b,m,c] := unitsOf linked | throw (IO.userError "wrong schedule")
  let .ok () reached := Machine.runUnits 46 [a,b] s | throw (IO.userError "missing tables")
  let .isTrue clean := (inferInstance : Decidable (reached.jobs = #[] ∧ reached.microtaskErrors = #[]))
    | throw (IO.userError "table initialization left pending work or callback errors")
  have same : linkState World.probe reached.display reached = reached := by
    have host : World.probe.init = reached.world.state := Subsingleton.elim (α := Unit) _ _
    rw [linkState, ← clean.1, ← clean.2, host]
  let some first := a.env.vars.lookup "table" | throw (IO.userError "missing table binding")
  let some second := b.env.vars.lookup "twin" | throw (IO.userError "missing twin binding")
  for rows in [[m,c], [c,m]] do
    let .fuel := Machine.runUnits 18 rows reached | throw (IO.userError "iterator completed at 18 ticks")
    let .ok () _ := Machine.runUnits 19 rows reached | throw (IO.userError "iterator exhausted at 19 ticks")
    -- Check the machine witness at the last exhausted and first successful budget.
    let some ⟨last, _, 19, _, _, ⟨trace⟩⟩ := DenseDecision.trace? none reached [first, second] rows
      | throw (IO.userError "expected a machine trace with first success at 19 ticks")
    have runs := trace.machine World.probe reached.display
    have _short : Machine.runUnits 18 rows reached = .fuel := by
      simpa only [same, show 18 < 19 by decide, ↓reduceIte] using runs 18
    have _first : Machine.runUnits 19 rows reached = .ok () (linkState World.probe reached.display last) := by
      simpa only [same, Nat.lt_irrefl, ↓reduceIte] using runs 19
  -- A copied table may supply another spread only where the original
  -- depth checker can retain its dense shape for the following rows.
  let reuse := (4, Stmt.decl .const "reuse" (.arr [.spreadArg (.var "copy")]))
  check [table, copy, marker, reuse] [table, copy, reuse, marker] true
  check [empty, copy, marker, reuse] [empty, copy, reuse, marker] false (some false)
  let three := (0, Stmt.decl .const "table" (.arr (List.replicate 3 (.str "t"))))
  check [table, twin, combined, marker, reuse] [table, twin, combined, reuse, marker] true
  check [three, twin, combined, marker, reuse] [three, twin, combined, reuse, marker] false (some false)
  check [table, copy, reuse, marker] [table, copy, marker, reuse] true
  let wrong := (4, Stmt.decl .const "reuse" (.arr [.spreadArg (.var "table")]))
  check [table, copy, marker, reuse] [table, copy, wrong, marker] false
  -- The unchanged consumer still needs a supplier retained at the
  -- original depth, even though the exchange stops before it.
  for (supplier, accepted) in [(table, true), (three, false)] do
    let late := [supplier, twin, marker, combined, reuse]
    let early := [supplier, twin, combined, marker, reuse]
    check late early accepted (some accepted)
    check early late accepted (some accepted)
  check [table, marker, copy, reuse] [table, copy, marker, wrong] false
  -- Only one ordering retains the fresh literal after an empty spread
  -- invalidates the previous table environment.
  let fromTwin := (4, Stmt.decl .const "reuse" (.arr [.spreadArg (.var "twin")]))
  check [empty, twin, copy, fromTwin] [empty, copy, twin, fromTwin] false (some false)
  check [empty, copy, twin, fromTwin] [empty, twin, copy, fromTwin] false (some false)
  let peer := (4, Stmt.decl .const "peer" (.str "second"))
  for first in [marker, discarded] do
    let late := [table, first, peer, copy]
    let early := [table, copy, first, peer]
    check late early true none (some [2, 1])
    check early late true none (some [1, 2])
  check [table, twin, marker, peer, copy] [table, twin, changed, marker, peer] false
  check [table, marker, peer, copy] [copy, table, marker, peer] false
  -- A too-wide intermediate copy loses the entire table environment.
  -- The later read still names the original table, not the copy.
  let five := (0, Stmt.decl .const "table" (.arr (List.replicate 5 (.str "s"))))
  let label := (5, Stmt.decl .const "label" (.arr [.str "date:", .spreadArg (.var "table")]))
  check [five, ten, combined, marker, label] [five, ten, combined, label, marker] false (some false)
  check [table, ten, combined, marker, label] [table, ten, combined, label, marker] true
  let blank := (4, Stmt.decl .const "empty" (.arr []))
  let small := (6, Stmt.decl .const "small" (.arr [.spreadArg (.var "empty")]))
  let keep := (7, Stmt.expr (.arr [.str "retained"]))
  for (supplier, accepted) in [(table, true), (five, false)] do
    let fixed := [supplier, ten, blank]
    let late := fixed ++ [marker, keep, combined, label, small]
    let early := fixed ++ [combined, label, small, marker, keep]
    check late early accepted (some accepted) (some [4,3,5,4,6,5])
    check early late accepted (some accepted) (some [5,4,3,6,5,4])

  -- The discard and the consumer stay put around a two-copy move.
  let fixed := [table, twin, drain]
  let late := fixed ++ [marker, copy, label, reuse]
  let early := fixed ++ [copy, label, marker, reuse]
  check late early true none (some [3,4])
  check early late true none (some [4,3])
