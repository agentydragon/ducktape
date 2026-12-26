module

import CoreJS.Machine.Job

open CoreJS

private def getter := Expr.get (.var "box") (.str "value")

private def expect (label : String) (e : Expr) (expected : Float) (w := World.probe) : IO Unit := do
  let fail := Func.mk (.fixed "") .normal false [] [.throw (.num 17)]
  let program := Program.single [
    .decl .const "box" (.obj [.getter (.str "value") fail]),
    .throw e]
  let .throw (.num actual) _ := Machine.runProgram w [] 128 program
    | throw (IO.userError s!"{label}: expected a number")
  unless actual == expected do throw (IO.userError s!"{label}: got {actual}")

public def main : IO Unit := do
  let write := Expr.assign (.member (.var "box") (.str "x")) (.num 4)
  let read := Expr.get (.var "box") (.str "x")
  let seq := Expr.seq write (.binary .add read (.num 1))
  expect "discard first value but keep write" seq 5
  expect "throw skips missing name" (.seq getter (.var "missing")) 17
  expect "throw on right" (.seq write getter) 17
  expect "falsy and" (.logical .and (.num 0) getter) 0
  expect "truthy or" (.logical .or (.num 5) getter) 5
  expect "zero is present" (.logical .nullish (.num 0) getter) 0
  expect "zero is falsy" (.logical .or (.num 0) getter) 17
  expect "null selects the getter" (.logical .nullish .null getter) 17
  expect "skip alternate" (.cond (.unary .not (.num 0)) (.num 3) getter) 3
  expect "skip consequent" (.cond (.bool false) getter (.num 4)) 4
  expect "throw in condition" (.cond (.unary .not getter) (.num 3) (.num 4)) 17
  let kindOf := Expr.prim (.globalTypeof "feature") []
  let guarded := Expr.logical .and (.binary .strictEq kindOf (.str "object")) getter
  let observe (reply : HostResult) := { World.probe with
    globalTypeof := fun name s => if name == "feature" then some (reply, s) else none }
  expect "global typeof enables getter" guarded 17 (observe (.ret (.str "object")))
  expect "global typeof throws before getter" guarded 23 (observe (.throw (.num 23)))
  let query := Stmt.throw (.unary .typeof (.var "later"))
  let .throw (.str kind) _ := Machine.runProgram World.probe [] 64 (.single [query])
    | throw (IO.userError "typeof on an unresolvable name threw")
  unless kind == .text "undefined" do throw (IO.userError "wrong typeof result")
  let .throw (.error .reference _) _ := Machine.runProgram World.probe [] 64
      (.single [query, .decl .let_ "later" (.num 1)])
    | throw (IO.userError "typeof skipped a binding in the temporal dead zone")
  pure ()
