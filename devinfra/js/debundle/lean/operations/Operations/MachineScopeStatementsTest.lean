module

import Operations.MachineScopeCheck
import EsmSplit.CoreJS.UnitMatch

open CoreJS EsmSplit.Approaches.Operations.MachineScope

private def save (value : Expr) : Stmt := .expr (.assign (.var "result") value)

private def expect (label : String) (stmt : Stmt) (expected : Float) : IO Unit := do
  unless supported stmt do throw (IO.userError s!"{label}: scope check failed")
  let program := Program.single [
    .decl .let_ "result" (.num 0), .decl .const "err" (.num 10), stmt,
    .throw (.binary .add (.var "result") (.var "err"))]
  let .throw (.num actual) _ := Machine.runProgram World.probe [] 192 program
    | throw (IO.userError s!"{label}: expected numeric result")
  unless expected == actual do throw (IO.userError s!"{label}: got {actual}")

private def checkOpaque : IO Unit := do
  let decls := [("result", DeclKind.var)]
  let funs : List OpaqueHoist := [("helper", 0, .ordinary false)]
  let vars : List (Name × Addr) := [("result", ⟨1, 0⟩), ("helper", ⟨1, 1⟩), ("input", ⟨1, 2⟩)]
  let env : Env := ⟨vars, .undef, none⟩
  for action in [OpaqueRun.world, .closures [("result", 0, false)]] do
    let stmt := Stmt.opaque 7 decls funs ["input", "missing"] action
    unless supported stmt do throw (IO.userError "opaque statement failed scope check")
    let agrees := fun name =>
      let other := { env with vars := (name, ⟨1, 3⟩) :: vars }
      (LinkedBehavior.sameUnits? [(0, stmt, env)] [(0, stmt, other)]).isSome
    unless agrees "unrelated" do throw (IO.userError "unrelated binding blocked opaque scope")
    for name in ["result", "helper", "input", "missing"] do
      if agrees name then throw (IO.userError s!"opaque scope ignored changed binding: {name}")

public def main : IO Unit := do
  checkOpaque
  let construct := Expr.new (.prim (.globalRef "RegExp") []) [.str "x", .str "g"]
  unless supported (.tryCatch (.block [save construct]) none
      (.block [save (.regexp ⟨"x", "g"⟩)])) do
    throw (IO.userError "constructor with literal fallback")
  expect "normal skips catch" (.tryCatch (.block [save (.num 2)]) none
    (.block [save (.num 9)])) 12
  expect "unbound catch keeps prior effects" (.tryCatch
    (.block [save (.num 1), .throw (.num 3), save (.num 9)]) none
    (.block [save (.binary .add (.var "result") (.num 4))])) 15
  expect "catch shadows outer binding" (.tryCatch (.block [.throw (.num 3)]) (some "err")
    (.block [.decl .const "copy" (.var "err"), save (.var "copy")])) 13
  expect "rethrow reaches outer catch" (.tryCatch
    (.block [.tryCatch (.block [.throw (.num 1)]) none (.block [.throw (.num 7)])])
    (some "err") (.block [save (.var "err")])) 17
  expect "skip throwing alternate" (.ite (.num 1) (save (.num 6)) (.throw (.num 3))) 16
  expect "choose alternate" (.ite (.num 0) (.throw (.num 3)) (save (.num 8))) 18
  expect "catch throwing test" (.tryCatch
    (.ite (.var "missing") (save (.num 1)) (save (.num 2))) none (save (.num 7))) 17
  expect "finally sees outer binding" (.tryFinally
    (.block [.decl .const "err" (.num 3), save (.var "err")])
    (save (.binary .add (.var "result") (.var "err")))) 23
  expect "normal finalizer preserves throw and effects" (.tryCatch
    (.tryFinally (.throw (.num 3)) (save (.num 5))) (some "err")
    (save (.binary .add (.var "result") (.var "err")))) 18
  expect "throw overrides continue" (.tryFinally .cont (.throw (.num 7))) 7
  expect "break overrides throw" (.breakScope (.tryFinally (.throw (.num 2)) .brk)) 10
  expect "break crosses unrelated label" (.labelScope "outer" (.block [
    .labelScope "inner" (.tryFinally (.breakTo "outer") (save (.num 6))), save (.num 7)])) 16
  let jump := Stmt.labelContinue "outer" (.tryFinally .brk (.continueTo "outer"))
  unless supported jump do throw (IO.userError "labelled continue rejected")
  let .ok .cont _ := Machine.execStmt 64 ⟨[], .undef, none⟩ jump (initialState World.probe 1 [])
    | throw (IO.userError "labelled continue did not override break")
  let pause := Stmt.expr (.prim .awaitValue [.var "pending"])
  if supported (.tryCatch (.block []) none (.block [pause])) then
    throw (IO.userError "accepted a handler that could retain the stack")
  if supported (.tryFinally (.block []) (.block [pause])) then
    throw (IO.userError "accepted a finalizer that could retain the stack")
