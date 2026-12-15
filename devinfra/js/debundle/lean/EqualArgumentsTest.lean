module

import EsmSplit.CoreJS.EqualArguments

public section

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink.EqualArguments

private def program (arg : Expr) (abrupt : Bool) : Program :=
  let callback := Expr.call (.var "write") [.var "x"]
  Program.single [
    .varDecl "live",
    .funDecl (.mk (.fixed "write") .normal false ["v"]
      [.expr (.assign (.var "live") (.var "v")), .ret (.var "v")]),
    .funDecl (.mk (.fixed "f") .normal false ["x"]
      [if abrupt then .throw callback else .ret callback]),
    .decl .const "result" (.call (.var "f") [arg]),
    .throw .null]

private def exercise (abrupt : Bool) : IO Unit := do
  let literal := program (.num 2) abrupt
  let sum := program (.binary .add (.num 1) (.num 1)) abrupt
  let a ← IO.ofExcept (checkLink literal)
  let b ← IO.ofExcept (checkLink sum)
  let some e := check a b | throw (IO.userError "missed equal arguments")
  let .num 2 := e.cut.site.argument | throw (IO.userError "wrong argument")
  let [(_, env)] := a.linked | throw (IO.userError "missing entry")
  let some live := env.vars.lookup "live" | throw (IO.userError "missing live cell")
  let call := (e.cut.site.withRest callFn 98 e.cut.rest).invoke (callFn 100)
    { a.ready with region := e.cut.site.id + 1 }
  for run in [call, runProgram World.probe [] 102 literal, runProgram World.probe [] 102 sum] do
    let .throw v state := run | throw (IO.userError "expected callback or suffix throw")
    let .ok (.num 2) _ := readCell live state | throw (IO.userError "lost callback effect")
    match abrupt, v, state.cellAt e.cut.site.result with
    | true, .num 2, some ⟨none, false⟩ | false, .null, some ⟨some (.num 2), false⟩ => pure ()
    | _, _, _ => throw (IO.userError "wrong continuation after callback")
  let different ← IO.ofExcept (checkLink (program (.binary .add (.num 1) (.num 2)) abrupt))
  if (check a different).isSome then throw (IO.userError "accepted mismatched argument")
  let some wrong := cut? different | throw (IO.userError "control did not reach a supported cut")
  let .num 3 := wrong.site.argument | throw (IO.userError "control did not evaluate to three")

def main : IO Unit := do
  exercise false
  exercise true

end
