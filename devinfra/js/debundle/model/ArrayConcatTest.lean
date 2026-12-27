module

import CoreJS.Runtime.ECMAScript.Array.Concat
import CoreJS.Machine.Basic
import ModelMachineExpr

public section

open CoreJS

private def advance (rest : List ArrayConcat.Pending) (next : ArrayConcat.Next) :=
  (next.1, next.2.toList ++ rest)

private def concatWorld : World where
  σ := List ArrayConcat.Pending
  init := []
  step := fun _ _ _ state => (.ret .undef, state)
  talk := fun
    | .host fn receiver args false, pending =>
      match ArrayConcat.start fn receiver args with
      | some next => advance pending next
      | none => (.unknown s!"unexpected method {fn}", pending)
    | .value value, pending :: rest => advance rest (ArrayConcat.resume pending value)
    | .threw value, _ :: rest => (.throw value, rest)
    | .value value, [] => (.done value, [])
    | _, pending => (.unknown "unexpected Array.concat conversation", pending)

private def concatWorldWithArrayIsArrayReadFailure : World :=
  { concatWorld with
    hostRef := fun
      | .property (.intrinsic ⟨"%Array%"⟩) "isArray", _ => none
      | ref, state => concatWorld.hostRef ref state }

private def concatScenario : M concatWorld (List Bool) := do
  let eval := ModelTest.runValue 1000 ⟨[], .undef, none⟩
  let call := Machine.call 1000

  let receiver ← eval (.arr [.num 1, .arr [.num 2, .num 3]])
  let nested ← getProp call receiver (.str "1")
  let sparse ← eval (.arr [.num 7, .num 8])
  discard (deleteProp sparse (.str "0"))

  let inheritedPrototype ← alloc
    { proto := some objectProto,
      props := [(.str "0", .data (.str "inherited") true true true)] }
  let spreadable ← alloc
    { proto := some inheritedPrototype,
      props := [(.str "length", .data (.num 2) true true true),
        (.str "1", .data (.str "object") true true true)] }
  setProp call (.obj spreadable) (.symbol (.wellKnown .isConcatSpreadable)) (.bool true)

  let plain ← eval (.obj [.init (.str "kind") (.str "plain")])
  let notSpreadable ← eval (.arr [.num 9])
  setProp call notSpreadable (.symbol (.wellKnown .isConcatSpreadable)) (.bool false)

  let method ← getProp call receiver (.str "concat")
  let result ← call method receiver [sparse, .obj spreadable, plain, notSpreadable]
  let length ← getProp call result (.str "length")
  let first ← getProp call result (.str "0")
  let nestedResult ← getProp call result (.str "1")
  let sparseHole ← hasProp (.str "2") result
  let sparseValue ← getProp call result (.str "3")
  let inheritedValue ← getProp call result (.str "4")
  let inheritedPresent ← hasProp (.str "4") result
  let objectValue ← getProp call result (.str "5")
  let plainValue ← getProp call result (.str "6")
  let notSpreadValue ← getProp call result (.str "7")

  let receiverWithHook ← eval (.arr [.num 4])
  setProp call receiverWithHook (.symbol (.wellKnown .isConcatSpreadable)) (.bool false)
  let receiverResult ← call method receiverWithHook [.str "tail"]
  let receiverLength ← getProp call receiverResult (.str "length")
  let receiverElement ← getProp call receiverResult (.str "0")
  let tail ← getProp call receiverResult (.str "1")

  pure [length == .num 8, first == .num 1, nestedResult == nested,
    sparseHole == .bool false, sparseValue == .num 8, inheritedPresent == .bool true,
    inheritedValue == .str "inherited", objectValue == .str "object", plainValue == plain,
    notSpreadValue == notSpreadable, receiverLength == .num 2, receiverElement == receiverWithHook,
    tail == .str "tail"]

private def throwingHookScenario : M concatWorld Bool := do
  let getter ← alloc
    { proto := some functionProto, props := [],
      code := some (.closure (.mk (.fixed "get") .method false [] [.throw (.str "concat hook")])
        ⟨[], .undef, none⟩ []) }
  let source ← alloc { proto := some objectProto, props := [] }
  defineOwn source (.symbol (.wellKnown .isConcatSpreadable))
    { kind := .accessor (.getter (.obj getter) none), configurable := some true }
  let eval := ModelTest.runValue 500 ⟨[], .undef, none⟩
  let call := Machine.call 500
  let receiver ← eval (.arr [])
  let method ← getProp call receiver (.str "concat")
  let result ← attempt (call method receiver [.obj source])
  pure (result matches .error (.str "concat hook"))

private def publicArrayIsArrayNotRead : M concatWorldWithArrayIsArrayReadFailure Bool := do
  let eval := ModelTest.runValue 500 ⟨[], .undef, none⟩
  let call := Machine.call 500
  let child ← eval (.arr [.num 2])
  let receiver ← eval (.arr [.num 1])
  let method ← getProp call receiver (.str "concat")
  let result ← call method receiver [child]
  return (← getProp call result (.str "length")) == .num 2 &&
    (← getProp call result (.str "1")) == .num 2

private def genericReceiver : M concatWorld Val := do
  let eval := ModelTest.runValue 300 ⟨[], .undef, none⟩
  let call := Machine.call 300
  let array ← eval (.arr [])
  let method ← getProp call array (.str "concat")
  let receiver ← eval (.obj [.init (.str "length") (.num 0)])
  call method receiver [.str "tail"]

private def customConstructor : M concatWorld Val := do
  let eval := ModelTest.runValue 300 ⟨[], .undef, none⟩
  let call := Machine.call 300
  let receiver ← eval (.arr [.num 1])
  let constructor ← eval (.obj [])
  setProp call receiver (.str "constructor") constructor
  let method ← getProp call receiver (.str "concat")
  call method receiver []

private def fractionalSpreadableLength : M concatWorld Val := do
  let eval := ModelTest.runValue 500 ⟨[], .undef, none⟩
  let call := Machine.call 500
  let receiver ← eval (.arr [])
  let source ← eval (.obj [.init (.str "length") (.num 1.5), .init (.str "0") (.str "first")])
  setProp call source (.symbol (.wellKnown .isConcatSpreadable)) (.bool true)
  let method ← getProp call receiver (.str "concat")
  call method receiver [source]

private def checkUnknown (result : Res concatWorld Val) (expected : String) : IO Unit := do
  let reason := match result with
    | .unknown (.model message) _ | .unknown (.world message) _ => message
    | _ => ""
  unless (reason.splitOn expected).length > 1 do
    throw (IO.userError s!"expected Array.concat to refuse {expected}, got {reason}")

def main : IO Unit := do
  let results ← match concatScenario (initialState concatWorld 1 []) with
    | .ok results _ => pure results
    | .unknown reason _ => throw (IO.userError s!"Array.concat scenario failed: {reason.message}")
    | .throw _ _ => throw (IO.userError "Array.concat scenario unexpectedly threw")
    | .fuel => throw (IO.userError "Array.concat scenario exhausted fuel")
    | .violated promise => throw (IO.userError s!"Array.concat scenario violated {promise}")
  unless results.all id do
    throw (IO.userError s!"Array.concat cases failed: {results}")

  let getterThrew ← match throwingHookScenario (initialState concatWorld 1 []) with
    | .ok result _ => pure result
    | .unknown reason _ => throw (IO.userError s!"Array.concat hook read failed: {reason.message}")
    | .throw _ _ => throw (IO.userError "Array.concat hook throw was not caught")
    | .fuel => throw (IO.userError "Array.concat hook read exhausted fuel")
    | .violated promise => throw (IO.userError s!"Array.concat hook read violated {promise}")
  unless getterThrew do
    throw (IO.userError "Array.concat did not propagate the spreadability getter throw")

  let internalBrand ← match publicArrayIsArrayNotRead (initialState concatWorldWithArrayIsArrayReadFailure 1 []) with
    | .ok result _ => pure result
    | .unknown reason _ => throw (IO.userError s!"Array.concat brand check failed: {reason.message}")
    | .throw _ _ => throw (IO.userError "Array.concat brand check unexpectedly threw")
    | .fuel => throw (IO.userError "Array.concat brand check exhausted fuel")
    | .violated promise => throw (IO.userError s!"Array.concat brand check violated {promise}")
  unless internalBrand do
    throw (IO.userError "Array.concat read the public Array.isArray property")

  checkUnknown (genericReceiver (initialState concatWorld 1 []))
    "requires an ordinary array receiver"
  checkUnknown (customConstructor (initialState concatWorld 1 []))
    "requires the intrinsic array species"
  checkUnknown (fractionalSpreadableLength (initialState concatWorld 1 []))
    "unsupported length of spreadable Array.concat source"

  for result in results do IO.println (toString result)
  IO.println (toString getterThrew)
  IO.println (toString internalBrand)
  IO.println "true"
  IO.println "true"
  IO.println "true"

end
