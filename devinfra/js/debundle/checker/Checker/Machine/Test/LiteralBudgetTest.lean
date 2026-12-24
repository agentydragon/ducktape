module

import Checker.Machine.LiteralBudget
import Checker.Machine.LiteralObject
import Checker.Machine.NestedArray
import Checker.Machine.Object
import EsmSplit.CoreJS.Equivalence.StateMatch

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

private def boundary (e : Expr) (expected : Nat) (kind : DeclKind := .var) (literal : Bool := true) : IO Unit := do
  let p := Program.single [.decl kind "saved" e, .decl .const "later" (.num 0)]
  let .ok linked ready := link p (initialState World.probe p.regions []) | throw (IO.userError "link")
  let [u, _] := unitsOf linked | throw (IO.userError "schedule")
  let check := match e with
    | .obj _ => MachineObject.check?
    | _ => MachineLiteralBudget.check?
  let some b := check ready u | throw (IO.userError "missing allocation")
  unless b.threshold == expected do throw (IO.userError "wrong cost")
  let .fuel := Machine.runUnits (expected-1) [u] ready | throw (IO.userError "completed early")
  let .ok () done := Machine.runUnits expected [u] ready | throw (IO.userError "stopped at threshold")
  let .ok (.obj a) _ := readVar u.env "saved" done | throw (IO.userError "missing object")
  unless a.region == u.id+1 && done.region == 0 && (StateMatch.probe done b.next).isSome do
    throw (IO.userError "wrong allocation or publication")
  if let .obj ps := e then
    let publication := MachineObject.publication? ready u
    let budget := MachineObject.budget? ready u.id kind "saved" ps u.env
    unless publication.isSome == literal && budget.isSome == literal do
      throw (IO.userError "unexpected literal publication classification")
    if let some pub := publication then
      unless pub.val.threshold == expected && (StateMatch.probe done pub.val.next).isSome do
        throw (IO.userError "publication differs from machine execution")
    if let some plan := budget then
      unless plan.val.threshold == expected && (StateMatch.probe done plan.val.next).isSome do
        throw (IO.userError "operand budget differs from machine execution")
    let some dest := u.env.vars.lookup "saved" | throw (IO.userError "missing destination")
    let cells := ready.cells.modify dest.region (·.modify dest.index fun b => { b with mutable := false })
    if (MachineObject.check? {ready with cells} (u.id, .decl .var "saved" e, u.env)).isSome then
      throw (IO.userError "published to a frozen var")
  for name in ["later", "missing"] do
    if (check ready (u.id, .decl .var name e, u.env)).isSome then
      throw (IO.userError "accepted a missing or uninitialized destination")
  for bad in [Expr.var "later", .unary .not (.var "later")] do
    if (MachineLiteralBudget.check? ready (u.id, .decl .var "saved" (.arr [bad]), u.env)).isSome then
      throw (IO.userError "treated a binding read as a literal")

/-- Compare the complete plan with ordinary execution, including property
order, descriptors, allocation addresses and the published binding. -/
private def record (ps : List PropDef) (batched : Bool) (ticks : Nat) : IO Unit := do
  boundary (.obj ps) (ticks-1)
  let p := Program.single [.decl .var "saved" (.obj ps)]
  let .ok linked ready := link p (initialState World.probe p.regions []) | throw (IO.userError "link")
  let [u] := unitsOf linked | throw (IO.userError "schedule")
  unless (MachineLiteralObject.check? ready {} ps).isSome == batched do
    throw (IO.userError "unexpected literal field classification")
  let some plan := MachineNestedArray.planOn? (fun _ => True) ready u
    | throw (IO.userError "missing record plan")
  unless plan.ticks == ticks do throw (IO.userError "changed the nested record budget")
  let .ok () done := Machine.runUnits ticks [u] ready | throw (IO.userError "record did not complete")
  unless (StateMatch.probe done plan.next).isSome do throw (IO.userError "record differs from machine execution")

/-- The scope index must select the first binding, even if the previous
module bound the same name in the opposite order. A cached address gives
no permission to write a frozen cell. -/
private def indexedPublication : IO Unit := do
  -- Allocate siblings and overwrite a field before publication. A late
  -- refusal must leave the same starting state available for the retry.
  let e := Expr.arr [.arr [.num 0], .obj [
    .init (.str "items") (.arr [.num 1]),
    .init (.str "items") (.arr [.var "other", .unary .neg (.var "other")])]]
  let p := Program.single [.decl .var "saved" e, .decl .const "other" (.num 7)]
  let .ok linked initial := link p (initialState World.probe p.regions []) | throw (IO.userError "link")
  let [u, _] := unitsOf linked | throw (IO.userError "schedule")
  let some a := u.env.vars.lookup "saved" | throw (IO.userError "saved")
  let some b := u.env.vars.lookup "other" | throw (IO.userError "other")
  let row (first second : Addr) : LinkedUnit :=
    (u.id, u.stmt, {u.env with vars := [("saved",first),("saved",second),("other",b)]})
  let good := row a b
  let bad := row b a
  let previous := ScopeIndex.of bad.env.vars none
  let current := ScopeIndex.of good.env.vars (some previous.val)
  if (MachineNestedArray.prepareOn? (fun _ => True) initial good (some current)).isSome then
    throw (IO.userError "indexed read of an uninitialized operand")
  let ready := initial.assign b (.num 7)
  if (MachineNestedArray.prepareOn? (fun r => r ≠ b.region) ready good (some current)).isSome then
    throw (IO.userError "indexed read outside the private regions")
  let some finish := MachineNestedArray.prepareOn? (fun _ => True) ready good (some current)
    | throw (IO.userError "indexed nested allocation refused")
  let plan := finish ()
  let some plain := MachineNestedArray.planOn? (fun _ => True) ready good
    | throw (IO.userError "unindexed nested allocation refused")
  let .ok () done := Machine.runUnits plan.ticks [good] ready | throw (IO.userError "nested allocation failed")
  unless plan.ticks == plain.ticks && (StateMatch.probe plan.next done).isSome do
    throw (IO.userError "indexed publication changed the budget or state")
  let changed := ScopeIndex.of bad.env.vars (some current.val)
  if (MachineNestedArray.prepareOn? (fun _ => True) ready bad (some changed)).isSome then
    throw (IO.userError "ignored a shadowing binding in another region")
  let frozen := {ready with cells := ready.cells.modify a.region (·.modify a.index fun x => {x with mutable := false})}
  if (MachineNestedArray.prepareOn? (fun _ => True) frozen good (some current)).isSome then
    throw (IO.userError "indexed publication ignored a frozen var")
  let .throw (.error .type _) _ := Machine.runUnits plan.ticks [good] frozen
    | throw (IO.userError "expected a frozen write to throw")
  pure ()

public def main : IO Unit := do
  indexedPublication
  record [] true 7
  record [.init (.str "z") (.unary .not (.num 0)), .init (.str "2") (.str "two"),
    .init (.str "a") .null] true 27
  record [.init (.str "x") (.num 1), .init (.str "y") (.num 2), .init (.str "x") (.num 3)] false 25
  record [.init (.str "inner") (.obj [.init (.str "n") (.num 4)])] false 21
  boundary (.regexp ⟨"tag", ""⟩) 4
  boundary (.arr [.num 0, .unary .neg (.num 1)]) 16
  boundary (.obj [.init (.str "north") (.unary .not (.num 0)), .init (.str "label") (.str "mask")]) 20
  boundary (.obj [.init (.str "n") (.num 8)]) 12 .const
  boundary (.obj [.init (.str "n") (.num 8)]) 12 .let_
  boundary (.obj [.init (.binary .mul (.num 2) (.num 3)) (.str "six"), .init .null (.bool true)]) 22 (literal := false)
