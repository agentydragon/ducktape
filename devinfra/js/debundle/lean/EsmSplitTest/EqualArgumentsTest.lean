module

import EsmSplit.CoreJS.Machine.Machine

public section

open CoreJS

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

private def exercise (arg : Expr) (expected : Float) (abrupt : Bool) : IO Unit := do
  let p := program arg abrupt
  let .ok linked ready := link p (initialState World.probe p.regions []) | throw (IO.userError "link failed")
  let [(_, env)] := linked | throw (IO.userError "missing entry")
  let some dest := env.vars.lookup "result" | throw (IO.userError "missing result cell")
  let .throw reason s := Machine.runUnits 128 (unitsOf linked) ready | throw (IO.userError "expected a throw")
  let .ok (.num written) _ := readVar env "live" s | throw (IO.userError "callback did not write live")
  unless written == expected do throw (IO.userError "wrong callback argument")
  match abrupt, reason, s.cellAt dest with
  | true, .num v, some ⟨none, false⟩ =>
    unless v == expected do throw (IO.userError "wrong value thrown by callback")
  | false, .null, some ⟨some (.num v), false⟩ =>
    unless v == expected do throw (IO.userError "wrong result before suffix throw")
  | _, _, _ => throw (IO.userError "wrong continuation after callback")

def main : IO Unit := do
  for abrupt in [false, true] do
    exercise (.num 2) 2 abrupt
    exercise (.binary .add (.num 1) (.num 1)) 2 abrupt
    exercise (.binary .add (.num 1) (.num 2)) 3 abrupt

end
