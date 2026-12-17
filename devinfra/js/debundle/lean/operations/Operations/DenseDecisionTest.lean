module

import Operations.DenseAudit
import EsmSplit.CoreJS.LinkedPivotCertificate

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def program (rows : List (Nat × Stmt)) : Program :=
  ⟨"main", [⟨"main", [], rows, []⟩]⟩

private def check (src dst : List (Nat × Stmt)) (expected : Bool) : IO Unit := do
  let pair ← IO.ofExcept (checkProbePair (program src) (program dst))
  let rows := OrderedMachine.scheduleRows pair
  let work := MachineFamily.prepare pair rows
  let script := ExchangeScript.scriptFor rows.before.units rows.after.units
  let ps := [HostPromise.nativeArrayIteration]
  -- Supply only the export and emptiness boundary. A changed tail must
  -- reach the joint suffix check rather than failing in test setup.
  let .isTrue exported := (inferInstance : Decidable (exportsMatchFrom pair.before pair.after = true))
    | throw (IO.userError "changed exports")
  let .isTrue empty := (inferInstance : Decidable (rows.before.full.isEmpty = rows.after.full.isEmpty))
    | throw (IO.userError "changed emptiness")
  have boundary : MachineFamily.Boundary work.pair :=
    ⟨pair.sameExports exported, by rwa [rows.before.all_eq, rows.after.all_eq]⟩
  let result := DenseDecision.joint? ps work script boundary
  unless result.isSome == expected do throw (IO.userError "wrong dense decision")
  if expected then
    let some ⟨ready⟩ := work.initial | throw (IO.userError "missing common state")
    unless (checkDenseExchange? ps pair.before pair.after ready script).isSome do
      throw (IO.userError "admitted an exchange rejected by projection")
    unless (MachineFamily.checkPair work ps).isOk do
      throw (IO.userError "missing machine checkpoint")
  if let some (machine, ⟨checked⟩) := result then
    have _checkpoint := machine.before
    have _all := checked.holds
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
  check [table, twin, marker, copy] [table, twin, changed, marker] false
  let inert := (3, Stmt.varDecl "unused")
  check [inert, table, marker, copy] [inert, table, copy, marker] false
  check [table, marker, copy, twin] [table, copy, marker, twin] true
  check [table, copy, marker, twin] [table, marker, copy, twin] true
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
  for rows in [[m,c], [c,m]] do
    let .fuel := Machine.runUnits 18 rows reached | throw (IO.userError "iterator completed at 18 ticks")
    let .ok () _ := Machine.runUnits 19 rows reached | throw (IO.userError "iterator exhausted at 19 ticks")
    let .fuel := runUnits 14 rows reached | throw (IO.userError "iterator completed at depth 14")
    let .ok () _ := runUnits 15 rows reached | throw (IO.userError "iterator exhausted at depth 15")
