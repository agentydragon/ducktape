module

import EditorInit.Deployment
import EditorInit.Page
import EsmSplit.CoreJS.Eval

public section

open CoreJS

private def world := EditorInit.page "https://example.test" {}

private def readPromise : M world Val :=
  evalExpr 100 {vars := [], this := .undef} (.prim (.globalRef "Promise") [])

private def closure (params : List Name) (body : List Stmt) : M world Val :=
  evalExpr 100 {vars := [], this := .undef} (.func (.mk (.fixed "") .normal false params body))

private def callMethod (receiver : Val) (key : String) (args : List Val) : M world Val := do
  let call := callFn 100
  call (← getProp call receiver (.str key)) receiver args

private def expectSlot (value : Val) (slot : PromiseSlot) : M world Unit := do
  let .obj addr := value | unknown "expected a Promise object"
  let object ← getNonProxyObj addr
  unless object.proto == some promiseProto && decide (object.promise = some slot) do
    unknown "unexpected Promise prototype or state"

private def scenario : M world Unit := do
  let ctor ← readPromise
  let executor ← closure ["resolve", "reject"] [
    .expr (.call (.var "resolve") [.num 1]),
    .expr (.call (.var "reject") [.num 2]),
    .throw (.num 3)]
  let first ← construct 100 ctor [executor]
  expectSlot first (.fulfilled (.num 1))

  let throwing ← closure [] [.throw (.num 4)]
  let second ← construct 100 ctor [throwing]
  expectSlot second (.rejected (.num 4))

  let fulfilled ← callMethod ctor "resolve" [.num 5]
  let rejected ← callMethod ctor "reject" [first]
  expectSlot fulfilled (.fulfilled (.num 5))
  expectSlot rejected (.rejected first)

  let handler := Val.host "handler must wait for a Promise job"
  let next ← callMethod fulfilled "then" [handler]
  let caught ← callMethod rejected "catch" [handler]
  expectSlot next .pending
  expectSlot caught .pending
  let state ← getState
  match state.world.state.promises.reactions.toList with
  | [(source1, .host handler1, .prim .undef, result1),
      (source2, .prim .undef, .host handler2, result2)] =>
    unless (← fromW source1) == fulfilled && (← fromW result1) == next &&
        (← fromW source2) == rejected && (← fromW result2) == caught &&
        handler == .host handler1 && handler == .host handler2 && next != caught do
      unknown "Promise reactions lost their receivers, handlers or result identities"
  | _ => unknown "unexpected Promise reactions"

private def wrongBrand : M world Val := do
  let obj ← alloc {proto := some promiseProto, props := []}
  callMethod (.obj obj) "then" []

private def changedSpecies : M world Val := do
  let promise ← callMethod (← readPromise) "resolve" []
  let ctor ← alloc {proto := some objectProto, props := []}
  let _ ← setProp (callFn 100) promise (.str "constructor") (.obj ctor)
  callMethod promise "then" []

def main : IO Unit := do
  let state := initialState world 1 []
  match scenario state with
  | .ok _ final =>
    unless final.world.state.pending.isEmpty do
      throw (IO.userError "unfinished Promise requests")
  | .unknown why _ => throw (IO.userError why.message)
  | _ => throw (IO.userError "synchronous Promise scenario failed")
  for check in [
      (do callFn 100 (← readPromise) .undef []), (do construct 100 (← readPromise) [.num 1]), wrongBrand] do
    match check state with
    | .throw _ _ => pure ()
    | _ => throw (IO.userError "expected a synchronous Promise exception")
  match changedSpecies state with
  | .unknown (.world "Promise.then requires the intrinsic species") _ => pure ()
  | .unknown why _ => throw (IO.userError why.message)
  | _ => throw (IO.userError "the model accepted a different Promise constructor")

end
