module

import Operations.MachineScopeAssign

open CoreJS EsmSplit.Approaches.Operations
open MachineScope

private def assignment : Expr :=
  .assign (.member (.var "base") (.var "key")) (.get (.var "source") (.var "key"))

private theorem named (x : Name) : Scoped (.var x) := by
  intro w e e' agree k l ret
  exact OrderedGlobalRead.Immediate.eval (.named (agree.vars x (by simp [Expr.free]))) ret

example : Scoped assignment :=
  Scoped.assignMember (named _) (named _) (Scoped.get (named _) (named _))

-- The function may capture live bindings beyond those in the target.
example (f : Func) : Scoped (.assign (.member (.var "target") (.var "key")) (.func f)) := by
  apply Scoped.assignMember (named _) (named _)
  intro w e e' agree k l ret
  exact OrderedGlobalRead.Immediate.eval (.inlineFunc agree) ret

private def exercise (abrupt : Bool) : IO Unit := do
  let failRead := Func.mk (.fixed "") .normal false [] [.throw (.num 1)]
  let setter := Func.mk (.fixed "") .normal false ["v"] [
    .expr (.assign (.member .this (.str "seen")) (.var "v")),
    if abrupt then .throw (.num 9) else .ret (.num 2)]
  let read := Func.mk (.fixed "") .normal false [] [
    .expr (.assign (.var "base") (.obj [])),
    .expr (.assign (.var "key") (.str "other")),
    .ret (.num 7)]
  let program := Program.single [
    .decl .const "proto" (.obj [.getter (.str "slot") failRead, .setter (.str "slot") setter]),
    .decl .const "alias" (.obj [.proto (.var "proto")]),
    .decl .let_ "base" (.var "alias"),
    .decl .let_ "key" (.str "slot"),
    .decl .const "source" (.obj [.getter (.str "slot") read]),
    .decl .const "result" assignment,
    .ite (.binary .strictEq (.var "result") (.num 7))
      (.throw (.get (.var "alias") (.str "seen"))) (.throw (.num 3))]
  let .throw (.num v) _ := Machine.runProgram true World.probe [] 256 program
    | throw (IO.userError "missing inherited setter outcome")
  unless v == (if abrupt then 9 else 7) do
    throw (IO.userError "wrong assignment result, receiver or abrupt completion")

public def main : IO Unit := do
  exercise false
  exercise true
