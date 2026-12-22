module

import EsmSplit.CoreJS.Machine.Machine
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup

public section

open CoreJS

private def checkReuse : M ECMAScriptStartup.world Unit := do
  let call := Machine.call 100
  let resolve := call (.host Promise.resolve) (.host Promise.identity)
  let fulfilled ← resolve [.num 5]
  let rejected ← call (.host Promise.reject) (.host Promise.identity) [fulfilled]
  let pending ← call (.host Promise.prototypeThen) fulfilled []
  for (promise, expected) in [(fulfilled, PromiseSlot.fulfilled (.num 5)),
      (rejected, .rejected fulfilled), (pending, .pending [])] do
    let before := (← getState).objectCount
    let result ← resolve [promise]
    let .obj addr := result | unknown "expected a Promise"
    unless result == promise && (← getState).objectCount == before do
      unknown "Promise.resolve changed identity or allocated another object"
    let object ← getNonProxyObj addr
    unless decide (object.promise = some expected) do
      unknown "Promise.resolve changed settlement"

def main : IO Unit := do
  match checkReuse (initialState ECMAScriptStartup.world 1 []) with
  | .ok _ _ => pure ()
  | .unknown why _ => throw (IO.userError why.message)
  | _ => throw (IO.userError "Promise.resolve unexpectedly threw")

end
