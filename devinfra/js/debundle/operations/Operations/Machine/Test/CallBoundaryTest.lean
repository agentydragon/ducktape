module

import Operations.Machine.CallBoundary

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations
open EsmSplit.Approaches.Operations.MachineCallBoundary

private abbrev host : World where
  σ := List String
  init := []
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  talk := fun
    | .host "choose" (.prim .undef) [] false, s => (.done (.host "outer"), s ++ ["choose"])
    | .host "inner" (.prim .undef) [] false, s => (.done (.prim (.num 3)), s ++ ["inner"])
    | .host "outer" (.prim .undef) [.prim (.num n)] false, s => (.done (.prim (.num n)), s ++ ["outer"])
    | .host "fail" (.prim .undef) [] false, s => (.throw (.prim (.str "failed")), s ++ ["fail"])
    | _, s => (.unknown "unexpected dispatch", s)

private def twoCalls (middle : Expr) := Program.single [
    .decl .const "first" (.call (.host "inner") []),
    .decl .const "middle" middle,
    .decl .const "second" (.call (.call (.host "choose") []) [.binary .add (.var "middle") (.num 2)])]

private def successiveCalls : IO Unit := do
  let p := twoCalls (.binary .add (.var "first") (.num 1))
  let link := (← IO.ofExcept (checkLink p)).forWorld host []
  let first ← IO.ofExcept (findCall link 98 0)
  let step ← IO.ofExcept (first.segment.next first.request.dispatch 1)
  let second := step.later.request
  unless second.callee == .host "outer" && second.args == [.num 6] &&
      second.state.world.state == ["inner", "choose"] do
    throw (IO.userError "second request did not use the first return and intervening binding")
  have _program : Machine.runProgram host [] 100 p =
      MachineSites.checkpoint 100 (step.later.resume second.dispatch) :=
    first.program.trans (congrArg (MachineSites.checkpoint 100) step.run)
  let .ok () done := step.later.resume second.dispatch | throw (IO.userError "second call failed")
  unless done.world.state == ["inner", "choose", "outer"] do
    throw (IO.userError "unexpected dispatch order")
  let other ← IO.ofExcept (first.segment.next (pure (.num 7)) 1)
  unless other.later.request.args == [.num 10] && other.later.request.state.world.state == ["choose"] do
    throw (IO.userError "replayed the first dispatch instead of using the supplied reply")
  if (first.segment.next (throwVal (.str "stop")) 1).isOk ||
      (first.segment.next (fun _ => .fuel) 1).isOk then
    throw (IO.userError "non-returning reply reached the second request")
  let failing := twoCalls (.call (.host "fail") [])
  let before ← IO.ofExcept (findCall ((← IO.ofExcept (checkLink failing)).forWorld host []) 98 0)
  let .throw (.str "failed") t := before.resume before.request.dispatch
    | throw (IO.userError "expected the intervening initializer to throw")
  unless t.world.state == ["inner", "fail"] do
    throw (IO.userError "unexpected effects at the intervening throw")
  unless before.segment.next before.request.dispatch 1 matches .error "initializer prefix did not complete" do
    throw (IO.userError "missed the intervening throw")

public def main : IO Unit := do
  successiveCalls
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
