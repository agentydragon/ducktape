module

import EsmSplit.CoreJS.Modules.LinkWorld
import EsmSplit.CoreJS.Machine.Machine
import EsmSplit.CoreJS.Equivalence.UnitMatch
import Operations.Machine.Projection

open CoreJS CoreJS.LinkedBehavior

open EsmSplit.Approaches.Operations

/-- Propose a literal using the reached machine operands. The mask can keep
an original row even when the projection succeeds. -/
private def prepare (s : State World.probe) (rows : List LinkedUnit) :
    Std.HashSet Nat → List LinkedUnit :=
  let proposed := rows.map fun u =>
    match u with
    | (id, .decl kind x e, env) =>
      match MachineProjection.project .empty s env e with
      | some result =>
        match result.value with
        | .str text => (id, .decl kind x (.str text), env)
        | _ => u
      | none => u
    | _ => u
  fun keep => rows.zipWith (fun u v => if keep.contains u.id then u else v) proposed

/-- Equal values at sufficient fuel need not have equal machine costs. -/
public def main : IO Unit := do
  let stmt := Stmt.decl .const "x" (.binary .add (.str "a") (.str "b"))
  let p : Program := ⟨"main", [⟨"main", [], [(0, stmt)], [("x", "x")]⟩]⟩
  let linked ← IO.ofExcept (checkLink p)
  let rows := unitsOf linked.linked
  let emit := prepare linked.ready rows
  let proposed := emit {}
  let keep := unmatchedUnitIds rows proposed
  let original := emit keep
  unless keep.contains 0 && (sameUnits? original rows).isSome do
    throw (IO.userError "unmatched projection did not retain the real linked row")
  let run := fun n us => Machine.runUnits n us linked.ready
  unless run 4 proposed matches .ok () _ do throw (IO.userError "folded literal did not finish in four ticks")
  unless run 4 original matches .fuel do throw (IO.userError "string addition did not retain its original budget")
  let .ok () a := run 32 original | throw (IO.userError "original did not finish")
  let .ok () b := run 32 proposed | throw (IO.userError "proposal did not finish")
  let some x := (linked.linked.head?).bind (fun row => row.2.vars.lookup "x") | throw (IO.userError "missing export")
  for s in [a, b] do
    unless readCell x s matches .ok (.str "ab") _ do throw (IO.userError "wrong final export")

  let stmtY := Stmt.decl .const "y" (.binary .add (.str "c") (.str "d"))
  let pair : Program := ⟨"main", [⟨"main", [], [(0, stmt), (1, stmtY)], [("x", "x"), ("y", "y")]⟩]⟩
  let pairLink ← IO.ofExcept (checkLink pair)
  let pairRows := unitsOf pairLink.linked
  let emitPair := prepare pairLink.ready pairRows
  let proposals := emitPair {}
  let mixed := emitPair (({} : Std.HashSet Nat).insert 0)
  let changed := unmatchedUnitIds pairRows mixed
  let retained := unmatchedUnitIds proposals mixed
  unless mixed.length == 2 && changed.size == 1 && changed.contains 1 &&
      retained.size == 1 && retained.contains 0 do
    throw (IO.userError "partial mask did not retain just the first of two foldable rows")
