module

import Operations.MachineCallBoundary

open CoreJS EsmSplit.Approaches.Operations.MachineCallBoundary

private abbrev host : World where
  σ := List String
  init := []
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  talk := fun
    | .host "choose" (.prim .undef) [] false, s => (.done (.host "outer"), s ++ ["choose"])
    | .host "inner" (.prim .undef) [] false, s => (.done (.prim (.num 3)), s ++ ["inner"])
    | .host "fail" (.prim .undef) [] false, s => (.throw (.prim (.str "failed")), s ++ ["fail"])
    | _, s => (.unknown "unexpected dispatch", s)

public def main : IO Unit := do
  let env : Env := ⟨[], .undef, none⟩
  let args := [Expr.call (.host "inner") [], .binary .add (.num 1) (.num 1)]
  let start := initialState host 1 []
  let find (fuel : Nat) (f : Expr) (xs : List Expr) :=
    locate fuel (.stmt env (.decl .const "answer" (.call f xs)), []) start
  let ⟨a, reached⟩ ← IO.ofExcept (find 100 (.host "outer") args)
  have _ := reached.initializer
  unless a.callee == .host "outer" && a.args == [.num 3, .num 2] && a.state.world.state == ["inner"] do
    throw (IO.userError "expected both evaluated operands and the inner call's effect")
  if (find 0 (.host "outer") args).isOk then
    throw (IO.userError "zero fuel reached the outer call")
  let choose := Expr.call (.host "choose") []
  let ⟨b, _⟩ ← IO.ofExcept (find 100 choose args)
  unless b.callee == a.callee && b.args == a.args && b.state.world.state == ["choose", "inner"] do
    throw (IO.userError "expected choose() before inner() and no outer dispatch")
  let failing := [Expr.call (.host "fail") []]
  let .throw (.str "failed") t := Machine.execStmt 100 env (.decl .const "answer" (.call choose failing)) start
    | throw (IO.userError "expected the argument to throw")
  unless t.world.state == ["choose", "fail"] do
    throw (IO.userError "unexpected effects before the argument threw")
  unless find 100 choose failing matches .error "initializer stopped before dispatch" do
    throw (IO.userError "expected the argument throw to stop before outer dispatch")
