module

import WindowClock.Eval

open CoreJS EsmSplit.Approaches.Operations WindowClock

private def env : Env := ⟨[], .undef, none⟩

public def main : IO Unit := do
  let d : WindowDeployment := {
    window := {}, startup := {}, checkStartup := true, json := .null
    replay := {now := #[11, 37]} }
  let w := (HostPromise.premisesFor [.ecmascript]).specialize d.world
  let r : ReplayWindowState := {
    calls := #["earlier"]
    input := {randomConsumed := 2, nowConsumed := 1, arraySortsConsumed := 3} }
  let s : State w := {initialState w 0 [] with world := {state := r, handed := #[]}}
  let .ok (.num ms) t := evalExpr (W := w) 3 env now s
    | throw (IO.userError "second reading did not complete")
  unless ms == 37 && t.world.state.calls == #["earlier", "Date.now"] do
    throw (IO.userError "wrong reading or call order")
  let .unknown (.world why) stopped := evalExpr (W := w) 3 env now t
    | throw (IO.userError "missing clock input did not stop the evaluator")
  unless why == "Date.now exhausted the deployment input" do throw (IO.userError why)
  for state in [t, stopped] do
    let cursor := state.world.state.input
    unless cursor.nowConsumed == 2 && cursor.randomConsumed == 2 && cursor.arraySortsConsumed == 3 &&
        state.world.state.calls == #["earlier", "Date.now"] do
      throw (IO.userError "cursor drift or extra recorded call")

  -- A populated tape does not establish the Date binding.
  let .unknown (.unansweredHostRef (.binding "Date")) missing :=
      evalExpr (W := d.world) 3 env now (initialState d.world 0 [])
    | throw (IO.userError "expected a missing binding without the ECMAScript contract")
  unless missing.world.state.input.nowConsumed == 0 do
    throw (IO.userError "an unresolved binding consumed a reading")
