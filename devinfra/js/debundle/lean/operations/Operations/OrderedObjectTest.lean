module

import Operations.OrderedObject

open CoreJS EsmSplit.Approaches.Operations
open MachineScope

private def record : Expr :=
  .obj [.init (.var "key") (.var "initial"),
        .init (.var "alias") (.get (.var "source") (.var "key"))]

private theorem named (x : Name) : Scoped (.var x) := by
  intro w e e' agree k l ret
  exact OrderedGlobalRead.Immediate.eval (.named (agree.vars x (by simp [Expr.free]))) ret

-- Neither the alias between computed keys nor the getter's behavior is
-- a premise of the initializer proof.
example : Scoped record :=
  Scoped.obj (.cons (named _) (named _) (.cons (named _) (Scoped.get (named _) (named _)) .nil))

example : Scoped (.obj []) := Scoped.obj .nil

-- A prototype setter is not a data field, even with an ordinary value.
example (value : Expr) : ¬ Fields [.proto value] := by
  intro fields
  cases fields

private def exercise (raises : Bool) : IO Unit := do
  let getter := Func.mk (.fixed "") .normal false []
    [if raises then .throw (.num 9) else .ret (.num 7)]
  let program := Program.single [
    .decl .const "key" (.str "count"),
    .decl .const "alias" (.var "key"),
    .decl .const "initial" (.num 1),
    .decl .const "source" (.obj [.getter (.str "count") getter]),
    .decl .const "result" record,
    .throw (.get (.var "result") (.var "key"))]
  let .throw (.num v) _ := Machine.runProgram true World.probe [] 128 program
    | throw (IO.userError "missing getter outcome")
  unless v == (if raises then 9 else 7) do
    throw (IO.userError "lost the overwrite or swallowed the getter's exception")

public def main : IO Unit := do
  exercise false
  exercise true
