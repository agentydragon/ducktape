module

import CoreJS.Machine.Basic
import CoreJS.Runtime.ECMAScript.Promise.Setup
import CoreJS.Runtime.ECMAScript.Startup.Basic

public section

open CoreJS

private def checkResolverPair : IO Unit := do
  let promise : WVal := .handle 0
  let thenable : WVal := .handle 1
  let (pair, state) := ({} : PromiseSetup.State).resolving promise
  let some (request, _, claimed) := PromiseSetup.invokeResolver pair.resolve thenable state none
    | throw (IO.userError "missing Promise resolve function")
  unless (request matches .get ..) && claimed.openPairs.isEmpty do
    throw (IO.userError "resolve did not claim its pair before reading then")
  let some (reentrant, _, afterReentrant) :=
      PromiseSetup.invokeResolver pair.reject (.prim .undef) claimed none
    | throw (IO.userError "missing Promise reject function")
  let inert := match reentrant with
    | .done (.prim .undef) => true
    | _ => false
  unless inert && afterReentrant.openPairs.isEmpty do
    throw (IO.userError "reentrant reject settled a claimed Promise pair")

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
  checkResolverPair
  match checkReuse (initialState ECMAScriptStartup.world 1 []) with
  | .ok _ _ => pure ()
  | .unknown why _ => throw (IO.userError why.message)
  | _ => throw (IO.userError "Promise.resolve unexpectedly threw")

end
