module

import EsmSplit.CoreJS.Modules.ProgramLink
import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Definition
import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Reflection

public section

open CoreJS

private def realm : World := { World.probe with errorRealm := some .standard }

private def start : State realm := { initialState realm 1 [] with region := 1 }

private def noCall : Call realm := fun _ _ _ => unknown "unexpected call"

private def checkFailure {α : Type} (name : String) (run : M realm α) : IO Unit := do
  let .ok (.error (.obj first)) after := attempt run start
    | throw <| IO.userError s!"{name}: expected a catchable object"
  let .ok (.error (.obj second)) final := attempt run after
    | throw <| IO.userError s!"{name}: second failure"
  let some err := final.objAt first | throw <| IO.userError s!"{name}: lost first error"
  unless first == ⟨1, 0⟩ && second == ⟨1, 1⟩ && err.proto == some (errorFamilyProto false (some .type)) do
    throw <| IO.userError s!"{name}: wrong region, allocation count or prototype"
  -- Rethrow the first error after inspecting the second equal-message error.
  -- Reading a missing own property completes; reading an unobserved one stops first.
  let inspectThenRethrow (key : String) : M realm Unit := do
    let _ ← readOwnProperty second (.str key)
    throwVal (.obj first)
  let .ok (.error (.obj caught)) _ := attempt (inspectThenRethrow "absent") final
    | throw <| IO.userError s!"{name}: lost the rethrow"
  unless caught == first do throw <| IO.userError s!"{name}: rethrow changed identity"
  for key in ["message", "stack"] do
    let .unknown (.model _) _ := attempt (inspectThenRethrow key) final
      | throw <| IO.userError s!"{name}: rethrow crossed an unobserved {key}"

def main : IO Unit := do
  let key := Val.host "opaque"
  checkFailure "descriptor" (toDesc noCall .null)
  checkFailure "defineProperties" (definePropertiesKeys .undef)
  checkFailure "descriptor read" (getOwnPropertyDescriptor .null key)
  checkFailure "descriptors" (getOwnPropertyDescriptors .undef)
  checkFailure "Object.hasOwn" (objectHasOwn .null key)
  checkFailure "hasOwnProperty" (hasOwnProperty .null .undef)
  checkFailure "Reflect.ownKeys" (reflectedOwnKeys .all (.bool false))
  checkFailure "Reflect.get" (reflectedGetWith (fun run => run) noCall [.null, key])
  checkFailure "Reflect.set" (reflectedSetWith (fun run => run) noCall [.undef, key])
  let .unknown (.model _) _ := attempt (hasOwnProperty .null key) start
    | throw <| IO.userError "hasOwnProperty must convert the key first"
  let .unknown (.model _) _ := attempt (descriptorInput (.error .type "opaque")) start
    | throw <| IO.userError "opaque engine error became a JS exception"
  let .unknown (.model _) _ := attempt (objectHasOwn .null key) { start with region := 2 }
    | throw <| IO.userError "missing region became a JS exception"
  let .ok (.error (.error .type _)) _ := attempt (objectHasOwn .null key) (initialState World.probe 0 [])
    | throw <| IO.userError "lost the opaque fallback"
