module

import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Push
import EsmSplit.CoreJS.Machine.Machine
import ModelMachineExpr

public section

open CoreJS

private def advance (rest : List ArrayPush.Pending) (next : ArrayPush.Next) :=
  (next.1, next.2.toList ++ rest)

private def pushWorld : World where
  σ := List ArrayPush.Pending
  init := []
  step := fun _ _ _ state => (.ret .undef, state)
  talk := fun
    | .host fn receiver args false, pending =>
      match ArrayPush.start fn receiver args with
      | some next => advance pending next
      | none => (.unknown s!"unexpected method {fn}", pending)
    | .value value, pending :: rest => advance rest (ArrayPush.resume pending value)
    | .threw value, _ :: rest => (.throw value, rest)
    | .value value, [] => (.done value, [])
    | _, pending => (.unknown "unexpected Array.push conversation", pending)

private def baseScenarios : M pushWorld (List Bool) := do
  let env : Env := ⟨[], .undef, none⟩
  let eval := ModelTest.runValue 500 env
  let call := Machine.call 500

  let ordinary ← eval (.arr [.num 10])
  let method ← getProp call ordinary (.str "push")
  let result ← call method ordinary [.num 20, .num 30]
  let ordinaryLength ← getProp call ordinary (.str "length")
  let first ← getProp call ordinary (.str "1")
  let second ← getProp call ordinary (.str "2")

  let unchanged ← eval (.arr [.str "first", .str "last"])
  let emptyResult ← call method unchanged []
  let unchangedLength ← getProp call unchanged (.str "length")
  let unchangedLast ← getProp call unchanged (.str "1")
  pure [result == .num 3, ordinaryLength == .num 3, first == .num 20, second == .num 30,
    emptyResult == .num 2, unchangedLength == .num 2, unchangedLast == .str "last"]

private def genericReceiver : M pushWorld Val := do
  let env : Env := ⟨[], .undef, none⟩
  let eval := ModelTest.runValue 300 env
  let call := Machine.call 300
  let array ← eval (.arr [])
  let method ← getProp call array (.str "push")
  let receiver ← eval (.obj [.init (.str "length") (.num 0)])
  call method receiver [.str "value"]

private def frozenLengthReceiver : M pushWorld Val := do
  let env : Env := ⟨[], .undef, none⟩
  let eval := ModelTest.runValue 300 env
  let call := Machine.call 300
  let .obj array ← eval (.arr []) | throwErr .type "Array allocation failed"
  defineOwn array (.str "length") { writable := some false }
  let method ← getProp call (.obj array) (.str "push")
  call method (.obj array) []

private def inheritedSetterReceiver : M pushWorld Val := do
  let setter ← alloc
    { proto := some functionProto, props := [],
      code := some (.closure (.mk (.fixed "set") .method false ["value"] [.ret .undef])
        ⟨[], .undef, none⟩ []) }
  defineOwn arrayProto (.str "0")
    { get := some .undef, set := some (.obj setter), configurable := some true }
  let env : Env := ⟨[], .undef, none⟩
  let eval := ModelTest.runValue 300 env
  let call := Machine.call 300
  let array ← eval (.arr [])
  let method ← getProp call array (.str "push")
  call method array [.num 7]

private def checkUnknown (result : Res pushWorld Val) (expected : String) : IO Unit := do
  let reason := match result with
    | .unknown (.model message) _ | .unknown (.world message) _ => message
    | _ => ""
  unless (reason.splitOn expected).length > 1 do
    throw (IO.userError s!"expected Array.push to refuse {expected}, got {reason}")

def main : IO Unit := do
  match baseScenarios (initialState pushWorld 1 []) with
  | .ok results _ =>
    unless results.all id do
      throw (IO.userError s!"ordinary Array.push cases failed: {results}")
    for result in results do IO.println (toString result)
  | .unknown reason _ => throw (IO.userError s!"ordinary Array.push failed: {reason.message}")
  | .throw _ _ => throw (IO.userError "ordinary Array.push unexpectedly threw")
  | .fuel => throw (IO.userError "ordinary Array.push exhausted fuel")
  | .violated promise => throw (IO.userError s!"ordinary Array.push violated {promise}")

  checkUnknown (genericReceiver (initialState pushWorld 1 []))
    "requires an ordinary array receiver"
  checkUnknown (frozenLengthReceiver (initialState pushWorld 1 []))
    "requires a writable array length"
  checkUnknown (inheritedSetterReceiver (initialState pushWorld 1 []))
    "requires an additional array length change"
  IO.println "true"
  IO.println "true"
  IO.println "true"

end
