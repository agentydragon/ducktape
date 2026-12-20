module

import Operations.Ordered.Execution
import EsmSplit.CoreJS.Equivalence.UnitMatch

open CoreJS EsmSplit.Approaches.Operations

private def scopes : IO Unit := do
  let pattern := BindingPattern.object [(.var "key", .array
    [some (.defaultValue (.name "x") (.var "fallback")), none] (some (.name "rest")))]
  let stmt := Stmt.bind .let_ pattern (.var "source")
  let units (x key fallback outer : Addr) : List LinkedUnit :=
    [(0, stmt, { vars := [("x", x), ("key", key), ("source", ⟨1, 3⟩),
        ("fallback", fallback), ("rest", ⟨1, 4⟩), ("x", outer)], this := .undef })]
  let x : Addr := ⟨1, 0⟩
  let key : Addr := ⟨1, 1⟩
  let other : Addr := ⟨1, 2⟩
  let source := units x key x other
  let accepts := fun us => (LinkedBehavior.sameUnits? source us).isSome && OrderedMachine.compatible source us
  unless accepts (units x key x key) do throw (IO.userError "shadowed binding blocked transfer")
  if accepts (units other key x x) || accepts (units x other x key) || accepts (units x key other key) then
    throw (IO.userError "redirected a target, computed key or default")

public def main : IO Unit := do
  scopes
  let pause := Expr.prim .awaitValue [.var "pending"]
  for pattern in [BindingPattern.object [(pause, .name "x")],
      .array [some (.defaultValue (.name "x") pause)] none] do
    if MachineScope.supported (.bind .const pattern (.var "source")) then
      throw (IO.userError "accepted a pattern that can save different frames")
  let pattern := BindingPattern.array [
    some (.defaultValue (.name "first") (.assign (.var "result") (.num 7))),
    some (.defaultValue (.name "second") (.var "missing"))] none
  let stmt := Stmt.tryCatch (.block [.bind .const pattern (.arr [])]) none
    (.block [.throw (.var "result")])
  unless MachineScope.supported stmt do throw (IO.userError "rejected throwing default")
  let p := Program.single [.decl .let_ "result" (.num 0), stmt]
  let .throw (.num v) _ := Machine.runProgram World.probe [] 192 p
    | throw (IO.userError "expected catch after failed binding")
  unless v == 7 do throw (IO.userError "lost the earlier default's write")
