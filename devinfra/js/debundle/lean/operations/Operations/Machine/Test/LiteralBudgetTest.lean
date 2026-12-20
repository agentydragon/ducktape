module

import Operations.Machine.LiteralBudget
import Operations.Machine.Object

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def boundary (e : Expr) (expected : Nat) : IO Unit := do
  let p := Program.single [.decl .var "saved" e, .decl .const "later" (.num 0)]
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
  unless a.region == u.id+1 && done.region == 0 && done.cells == b.next.cells do
    throw (IO.userError "wrong allocation or publication")
  for name in ["later", "missing"] do
    if (check ready (u.id, .decl .var name e, u.env)).isSome then
      throw (IO.userError "accepted a missing or uninitialized destination")
  for bad in [Expr.var "later", .unary .not (.var "later")] do
    if (MachineLiteralBudget.check? ready (u.id, .decl .var "saved" (.arr [bad]), u.env)).isSome then
      throw (IO.userError "treated a binding read as a literal")

public def main : IO Unit := do
  boundary (.regexp ⟨"tag", ""⟩) 4
  boundary (.arr [.num 0, .unary .neg (.num 1)]) 16
  boundary (.obj [.init (.str "north") (.unary .not (.num 0)), .init (.str "label") (.str "mask")]) 20
  boundary (.obj [.init (.str "button") (.obj [.init (.str "size") (.num 8)])]) 20
  boundary (.obj [.init (.binary .mul (.num 2) (.num 3)) (.str "six"), .init .null (.bool true)]) 22
