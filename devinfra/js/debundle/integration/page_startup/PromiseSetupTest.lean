module

import PageStartup.Page
import EsmSplit.CoreJS.Machine.Machine

public section

open CoreJS

private def world := PageStartup.page "https://example.test" {}

private def eval (expr : Expr) : M world Val :=
  Machine.run 100 (.expr ⟨[], .undef, none⟩ expr, []) >>= Machine.Ret.val?

private def readPromise : M world Val :=
  eval (.prim (.globalRef "Promise") [])

private def closure (params : List Name) (body : List Stmt) : M world Val :=
  eval (.func (.mk (.fixed "") .normal false params body))

private def callMethod (receiver : Val) (key : String) (args : List Val) : M world Val := do
  let call := Machine.call 100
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
  let first ← Machine.construct 100 ctor ctor [executor]
  expectSlot first (.fulfilled (.num 1))

  let throwing ← closure [] [.throw (.num 4)]
  let second ← Machine.construct 100 ctor ctor [throwing]
  expectSlot second (.rejected (.num 4))

  let fulfilled ← callMethod ctor "resolve" [.num 5]
  let rejected ← callMethod ctor "reject" [first]
  expectSlot fulfilled (.fulfilled (.num 5))
  expectSlot rejected (.rejected first)

  let handler ← closure [] []
  let next ← callMethod fulfilled "then" [handler]
  let caught ← callMethod rejected "catch" [handler]
  expectSlot next (.pending [])
  expectSlot caught (.pending [])
  -- Settled promises enqueue their reaction jobs at once, each with the derived promise's capability.
  let resolveNext ← match (← getState).jobs.toList with
    | [.reaction .fulfill (some forNext) (some handler1) argument1,
        .reaction .reject (some forCaught) (some handler2) argument2] =>
      unless forNext.promise == next && handler1 == handler && argument1 == .num 5 &&
          forCaught.promise == caught && handler2 == handler && argument2 == first && next != caught do
        unknown "Promise jobs lost their capabilities, handlers or arguments"
      pure forNext.resolve
    | _ => unknown "unexpected Promise jobs"
  -- A pending promise keeps the reaction until it settles. A non-callable handler is empty.
  let last ← callMethod next "then" [.num 0, handler]
  let .obj nextAddr := next | unknown "expected a Promise object"
  let reactions := match (← getNonProxyObj nextAddr).promise with
    | some (.pending reactions) => reactions
    | _ => []
  let [reaction] := reactions | unknown "expected one pending reaction"
  unless reaction.onFulfilled == none && reaction.onRejected == some handler &&
      (reaction.capability.map (·.promise)) == some last do
    unknown "unexpected pending reaction"
  let _ ← Machine.call 100 resolveNext .undef [.num 7]
  expectSlot next (.fulfilled (.num 7))
  match (← getState).jobs.toList.getLast? with
  | some (.reaction .fulfill (some forLast) none argument) =>
    unless forLast.promise == last && argument == .num 7 do unknown "the settled reaction lost its capability"
  | _ => unknown "settling a pending promise did not enqueue its reaction"

private def wrongBrand : M world Val := do
  let obj ← alloc {proto := some promiseProto, props := []}
  callMethod (.obj obj) "then" []

private def changedSpecies : M world Val := do
  let promise ← callMethod (← readPromise) "resolve" []
  let ctor ← alloc {proto := some objectProto, props := []}
  let _ ← setProp (Machine.call 100) promise (.str "constructor") (.obj ctor)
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
      (do Machine.call 100 (← readPromise) .undef []),
      (do let ctor ← readPromise; Machine.construct 100 ctor ctor [.num 1]), wrongBrand] do
    match check state with
    | .throw _ _ => pure ()
    | _ => throw (IO.userError "expected a synchronous Promise exception")
  match changedSpecies state with
  | .unknown (.world "Promise.then requires the intrinsic species") _ => pure ()
  | .unknown why _ => throw (IO.userError why.message)
  | _ => throw (IO.userError "the model accepted a different Promise constructor")

end
