module

import Operations.Machine.Scope.Assign
import Operations.Machine.Scope.Check
import EsmSplit.CoreJS.Equivalence.UnitMatch

open CoreJS EsmSplit.Approaches.Operations
open MachineScope

private def assignment : Expr :=
  .assign (.member (.var "base") (.var "key")) (.get (.var "source") (.var "key"))

private theorem named (x : Name) : Scoped (.var x) := by
  intro w e e' agree k l ret
  exact OrderedGlobalRead.Immediate.eval (.named (agree.vars x (by simp [Expr.free]))) ret

example : Scoped assignment :=
  Scoped.assign (ScopedTarget.member (named _) (named _)) (Scoped.get (named _) (named _))

-- The function may capture live bindings beyond those in the target.
example (f : Func) : Scoped (.assign (.member (.var "target") (.var "key")) (.func f)) := by
  apply Scoped.assign (ScopedTarget.member (named _) (named _))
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
  let .throw (.num v) _ := Machine.runProgram World.probe [] 256 program
    | throw (IO.userError "missing inherited setter outcome")
  unless v == (if abrupt then 9 else 7) do
    throw (IO.userError "wrong assignment result, receiver or abrupt completion")

private def checkScopes (expr : Expr) : IO Unit := do
  let stmt := Stmt.decl .const "result" expr
  let units (x y outer : Addr) : List LinkedUnit :=
    [(0, stmt, { vars := [("x", x), ("y", y), ("x", outer), ("result", ⟨1, 3⟩)],
                 this := .undef })]
  let x : Addr := ⟨1, 0⟩
  let y : Addr := ⟨1, 1⟩
  let other : Addr := ⟨1, 2⟩
  let matchesScope := fun us => (LinkedBehavior.sameUnits? (units x y other) us).isSome
  unless supported stmt && matchesScope (units x y y) do
    throw (IO.userError "a hidden outer binding changed the assignment")
  if matchesScope (units other y x) || matchesScope (units x other y) then
    throw (IO.userError "accepted a redirected assignment target or operand")

private def names : IO Unit := do
  let set := fun rhs => Expr.assign (.var "x") rhs
  let add := fun rhs => Expr.assignOp (.var "x") .add rhs
  let logical := Expr.assignLogical (.var "x")
  for op in [LogOp.or, .and, .nullish] do
    checkScopes (logical op (.var "y"))
  checkScopes (set (.var "y"))
  checkScopes (add (.var "y"))
  let run := fun stmts => Machine.runProgram World.probe [] 128 (.single stmts)
  -- x += (x = 5) uses the old 2 and stores and returns 7.
  let .throw (.num n) _ := run [.decl .let_ "x" (.num 2),
      .decl .const "result" (add (set (.num 5))), .throw (.binary .add (.var "result") (.var "x"))]
    | throw (IO.userError "missing compound result")
  unless n == 14 do throw (IO.userError "lost the saved value or the write")
  let fail := Expr.call (.func (.mk (.fixed "") .normal false [] [.throw (.num 17)])) []
  -- SetMutableBinding checks initialization before it checks writability.
  let .throw (.error .reference _) _ := run [.expr (set (.num 3)), .decl .const "x" (.num 1)]
    | throw (IO.userError "a direct write to an uninitialized const must throw ReferenceError")
  let later := Stmt.decl .let_ "x" (.num 1)
  let .throw (.num _) _ := run [.expr (set fail), later]
    | throw (IO.userError "simple assignment read the target before the RHS")
  let .throw (.error .reference _) _ := run [.expr (add fail), later]
    | throw (IO.userError "compound assignment evaluated the RHS before the TDZ read")
  let .throw (.error .reference _) _ := run [.expr (logical .or fail), later]
    | throw (IO.userError "logical assignment ran the RHS before GetValue")
  -- Short-circuit before either the throwing RHS or a write to the constant.
  for (op, old) in [(LogOp.or, 1), (.and, 0), (.nullish, 0)] do
    let .throw (.num result) _ := run [.decl .const "x" (.num old), .throw (logical op fail)]
      | throw (IO.userError "short-circuit failed")
    unless result == old do throw (IO.userError "logical assignment evaluated the skipped RHS")
  let .throw (.num result) _ := run [.decl .let_ "x" (.num 0),
      .decl .const "result" (logical .or (.num 40)), .throw (.binary .add (.var "result") (.var "x"))]
    | throw (IO.userError "missing logical assignment result")
  unless result == 80 do throw (IO.userError "logical assignment lost its result or write")
  for op in [set, add, logical .and] do
    let .throw (.error .type _) _ := run [.decl .const "x" (.num 1), .expr (op (.num 2))]
      | throw (IO.userError "wrote a constant binding")
    let .throw (.num _) _ := run [.decl .const "x" (.num 1), .expr (op fail)]
      | throw (IO.userError "a failed write masked an abrupt RHS")
    if (check (op (.prim .awaitValue [.num 1]))).isSome then
      throw (IO.userError "accepted a suspending assignment operand")

private def references : IO Unit := do
  let target := Target.member (.var "x") (.var "y")
  let post := Expr.update target true false
  let remove := Expr.delete (.var "x") (.var "y")
  let add := Expr.assignOp target .add
  unless (check (.assignLogical (.member .this (.str "key")) .nullish (.host "value"))).isSome do
    throw (IO.userError "rejected logical assignment with this and a host handle")
  for a in [post, remove, add (.num 1), .assignLogical target .or (.num 1)] do
    checkScopes a
    unless supported (.expr a) do throw (IO.userError "rejected a reference statement")
  let pause := Expr.prim .awaitValue [.num 1]
  for a in [Expr.update (.member pause .undef) false true, Expr.delete .undef pause, add pause,
      .assignLogical target .nullish pause, .assignLogical (.member pause .undef) .or (.num 1)] do
    if supported (.expr a) then throw (IO.userError "accepted a suspending operand")
  let run := fun props stmts => Machine.runProgram World.probe [] 256 (.single ([
    .decl .let_ "x" (.obj props), .decl .let_ "y" (.num 1),
    .decl .const "alias" (.var "x")] ++ stmts))
  -- Postfix returns the old numeric value, while a prefix decrement
  -- returns the new one. The numeric key denotes the string property.
  let .throw (.num n) _ := run [.init (.str "1") (.str "4")] [
      .decl .const "old" post, .throw (.binary .add (.var "old") (.update target false true))]
    | throw (IO.userError "missing numeric update")
  unless n == 8 do throw (IO.userError "incorrect prefix/postfix conversion")
  let fail := Func.mk (.fixed "") .normal false [] [.throw (.num 17)]
  let .throw (.bool true) _ := run [.getter (.str "1") fail] [.throw remove]
    | throw (IO.userError "delete read a getter or missed a configurable key")
  let .throw (.num v) _ := run [.getter (.str "1") fail] [.throw (add (.get .null .undef))]
    | throw (IO.userError "abrupt GetValue failed to skip RHS")
  unless v == 17 do throw (IO.userError "wrong abrupt value")
  let .unknown .. := run [] [.expr (.delete (.var "x") (.obj []))]
    | throw (IO.userError "object key coercion needs ToPrimitive")
  -- RHS changes both bindings. PutValue must still use the original pair.
  let rhs := Expr.seq (.assign (.var "x") (.obj [])) (.assign (.var "y") (.num 5))
  let .throw (.num result) _ := run [.init (.str "1") (.num 2)] [
      .expr (add rhs), .throw (.get (.var "alias") (.str "1"))]
    | throw (IO.userError "lost the computed reference")
  unless result == 7 do throw (IO.userError "compound assignment used a redirected target")

public def main : IO Unit := do
  names
  references
  exercise false
  exercise true
