module

import EsmSplit.CoreJS.Machine
import EsmSplit.CoreJS.PrivatePrefix

public section

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink.PrivatePrefix

private def program (init : Expr) (arg := "read") : Program :=
  Program.single [
    .funDecl (.mk (.fixed "read") .normal false [] [.ret (.num 7)]),
    .funDecl (.mk (.fixed "register") .normal false ["fn"] [.ret (.call (.var "fn") [])]),
    .decl .const "hidden" init,
    .decl .const "result" (.call (.var "register") [.var arg]),
    .throw (.var "result")]

private def numeric (flag : Bool) (arg : Expr) : Program :=
  Program.single [
    .funDecl (.mk (.fixed "id") .normal false ["x"] [.ret (.var "x")]),
    .decl .const "hidden" (.bool flag),
    .decl .const "result" (.call (.var "id") [arg]),
    .throw (.var "result")]

private def testNumbers : IO Unit := do
  let p := numeric false (.num 2)
  let q := numeric true (.binary .add (.num 1) (.num 1))
  let l ← IO.ofExcept (checkLink p)
  let r ← IO.ofExcept (checkLink q)
  let some e := check l r .numeric | throw (IO.userError "missed equivalent numeric arguments")
  have _pair := e.pair World.probe [] 95
  for (program, flag) in [(p, false), (q, true)] do
    let .throw (.num 2) t := Machine.runProgram World.probe [] 100 program
      | throw (IO.userError "lost numeric result")
    unless (t.cellAt e.cell).bind Binding.value == some (.bool flag) do
      throw (IO.userError "wrong private initializer")
  for arg in [Expr.binary .add (.num 1) (.num 2), .call (.var "id") [.num 2]] do
    let other ← IO.ofExcept (checkLink (numeric true arg))
    if (check l other .numeric).isSome then throw (IO.userError "accepted unequal or nested call argument")

def main : IO Unit := do
  testNumbers
  let l ← IO.ofExcept (checkLink (program (.bool false)))
  let r ← IO.ofExcept (checkLink (program (.bool true)))
  let some e := check l r | throw (IO.userError "did not match distinct literal prefixes")
  have _pair := e.pair World.probe [] 96
  for flag in [false, true] do
    let .throw (.num 7) final := Machine.runProgram World.probe [] 100 (program (.bool flag))
      | throw (IO.userError "lost callback or suffix")
    unless (final.cellAt e.cell).bind Binding.value == some (.bool flag) do
      throw (IO.userError "wrong private cell")
  let changed ← IO.ofExcept (checkLink (program (.bool true) "hidden"))
  if (check l changed).isSome then throw (IO.userError "accepted changed dispatch argument")
  let host := program (.prim (.globalRef "flag") [])
  let .unknown (.unansweredHostRef (.binding "flag")) _ := Machine.runProgram World.probe [] 100 host
    | throw (IO.userError "expected an unanswered prefix read")
  if (check l (← IO.ofExcept (checkLink host))).isSome then
    throw (IO.userError "accepted an interacting prefix")

end
