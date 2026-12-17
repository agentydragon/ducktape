module

import Operations.MachineCallBoundary

open CoreJS EsmSplit.Approaches.Operations.MachineCallBoundary

private abbrev host : World where
  σ := Bool
  init := false
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  talk := fun
    | .host "inner" (.prim .undef) [] false, false => (.done (.prim (.num 3)), true)
    | _, s => (.unknown "unexpected dispatch", s)

public def main : IO Unit := do
  let env : Env := ⟨[], .undef, none⟩
  let args := [Expr.call (.host "inner") [], .binary .add (.num 1) (.num 1)]
  let stmt := Stmt.decl .const "answer" (.call (.host "outer") args)
  let start := initialState host 1 []
  let findCall (fuel : Nat) := locate fuel (.stmt env stmt, []) start
  let ⟨a, reached⟩ ← IO.ofExcept (findCall 100)
  have _ := reached.initializer
  unless a.callee == .host "outer" && a.args == [.num 3, .num 2] && a.state.world.state do
    throw (IO.userError "expected both evaluated operands and the inner call's effect")
  if (findCall 0).isOk then
    throw (IO.userError "zero fuel reached the outer call")
