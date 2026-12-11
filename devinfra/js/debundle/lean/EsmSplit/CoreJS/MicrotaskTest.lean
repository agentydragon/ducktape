module

import EsmSplit.CoreJS.Microtask
import EsmSplit.CoreJS.Runtime.Web.Startup

public section

open CoreJS

private def enqueue (body : List Stmt) : Stmt :=
  .expr (.call (.host "queueMicrotask") [.func (.mk (.fixed "") .normal false [] body)])

private def runCallbacks (reverseOrder : Bool) : IO (List (Option Val)) := do
  let w := Startup.world {}
  let read := Stmt.throw (.var "value")
  let nested := enqueue [.ite (.binary .strictEq (.var "value") (.num 2)) (.ret (.num 99)) read]
  let write := Stmt.expr (.assign (.var "value") (.num 2))
  let first := enqueue [write, nested, .throw (.str "first")]
  let other := enqueue [read]
  let calls := if reverseOrder then [other, first] else [first, other]
  let init := runProgram w [] 1000 (.single (.decl .let_ "value" (.num 1) :: calls))
  let .ok () initial := init | throw (IO.userError "queue registration did not complete")
  let mut state := initial
  let mut results := []
  for remaining in (if reverseOrder then [1, 1, 0] else [2, 1, 0]) do
    match Microtask.runOne (w := w) Startup.takeMicrotask 1000 state with
    | .ok (some event) next =>
      unless next.world.state.toWindow.pendingMicrotasks == remaining do
        throw (IO.userError "wrong number of pending callbacks")
      match event.result with
      | .ok () => results := none :: results
      | .error (.prim value) => results := some value.val :: results
      | _ => throw (IO.userError "unexpected nonprimitive exception")
      state := next
    | .unknown why _ => throw (IO.userError why.message)
    | _ => throw (IO.userError "callback did not complete")
  let .ok none _ := Microtask.runOne (w := w) Startup.takeMicrotask 1000 state
    | throw (IO.userError "depleted queue delivered a callback")
  return results.reverse

def main : IO Unit := do
  let thrown := fun (v : Val) => some v
  let first := thrown (.str "first")
  let two := thrown (.num 2)
  let one := thrown (.num 1)
  unless (← runCallbacks false) == [first, two, none] do
    throw (IO.userError "later callbacks lost the write before the throw")
  unless (← runCallbacks true) == [one, first, none] do
    throw (IO.userError "reversing registration failed to change observations")
