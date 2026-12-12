module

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

def main : IO Unit := do
  let l ← IO.ofExcept (checkLink (program (.bool false)))
  let r ← IO.ofExcept (checkLink (program (.bool true)))
  let some e := check l r | throw (IO.userError "did not match distinct literal prefixes")
  have _pair := e.pair World.probe [] 96
  for flag in [false, true] do
    let .throw (.num 7) final := runProgram World.probe [] 100 (program (.bool flag))
      | throw (IO.userError "lost callback or suffix")
    unless (final.cellAt e.cell).bind Binding.value == some (.bool flag) do
      throw (IO.userError "wrong private cell")
  let changed ← IO.ofExcept (checkLink (program (.bool true) "hidden"))
  if (check l changed).isSome then throw (IO.userError "accepted changed dispatch argument")
  let host := program (.prim (.globalRef "flag") [])
  let .unknown (.unansweredHostRef (.binding "flag")) _ := runProgram World.probe [] 100 host
    | throw (IO.userError "expected an unanswered prefix read")
  if (check l (← IO.ofExcept (checkLink host))).isSome then
    throw (IO.userError "accepted an interacting prefix")

end
