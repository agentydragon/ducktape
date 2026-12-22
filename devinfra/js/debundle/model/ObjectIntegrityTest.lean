module

import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Integrity
import EsmSplit.CoreJS.Runtime.Object.Properties
import EsmSplit.CoreJS.Modules.ProgramLink

public section

open CoreJS

private def key := PropertyKey.str "x"
private def noCall : Call World.probe := fun _ _ _ => unknown "unexpected accessor invocation"

/-- preventExtensions keeps existing writes and refuses new keys; seal then makes the key undeletable
without freezing the object. -/
private def ordinaryLevels : M World.probe Bool := do
  let o ← alloc { proto := none, props := [(key, .data (.num 1) true true true)] }
  let before ← integrityCall (.isExtensible false) (.obj o)
  let returned ← integrityCall (.preventExtensions false) (.obj o)
  let after ← integrityCall (.isExtensible true) (.obj o)
  let added ← setFromResult noCall o (.obj o) (.str "y") (.num 2)
  let updated ← setFromResult noCall o (.obj o) key (.num 3)
  let frozenBeforeSeal ← integrityCall (.test .frozen) (.obj o)
  let sealedBeforeSeal ← integrityCall (.test .sealed) (.obj o)
  let _ ← integrityCall .seal (.obj o)
  let sealed ← integrityCall (.test .sealed) (.obj o)
  let frozen ← integrityCall (.test .frozen) (.obj o)
  let value ← readOwnProperty o key
  return before == .bool true && returned == .obj o && after == .bool false && !added && updated &&
    frozenBeforeSeal == .bool false && sealedBeforeSeal == .bool false &&
    sealed == .bool true && frozen == .bool false && value == some (.data (.num 3) true true false)

private def deleteSealed : M World.probe Val := do
  let o ← alloc { proto := none, props := [(key, .data (.num 1) true true true)] }
  let _ ← integrityCall .seal (.obj o)
  deleteProp (.obj o) (.str "x")

/-- An empty non-extensible object is frozen and sealed (TestIntegrityLevel has no property to check). -/
private def emptyLevels : M World.probe Bool := do
  let o ← alloc { proto := none, props := [] }
  let _ ← integrityCall (.preventExtensions true) (.obj o)
  return (← integrityCall (.test .frozen) (.obj o)) == .bool true &&
    (← integrityCall (.test .sealed) (.obj o)) == .bool true

private def primitives : M World.probe Bool := do
  return (← integrityCall (.preventExtensions false) (.num 1)) == .num 1 &&
    (← integrityCall .seal (.num 1)) == .num 1 &&
    (← integrityCall (.isExtensible false) (.num 1)) == .bool false &&
    (← integrityCall (.test .frozen) (.num 1)) == .bool true

def main : IO Unit := do
  let state := { initialState World.probe 1 [] with region := 1 }
  match ordinaryLevels state with
  | .ok true _ => pure ()
  | _ => throw (IO.userError "an integrity level disagrees with ECMA-262")
  match deleteSealed state with
  | .throw (.error .type _) _ => pure ()
  | _ => throw (IO.userError "deleting a sealed property did not throw")
  match emptyLevels state with
  | .ok true _ => pure ()
  | _ => throw (IO.userError "an empty non-extensible object is not frozen and sealed")
  match primitives state with
  | .ok true _ => pure ()
  | _ => throw (IO.userError "an Object integrity function disagrees on a primitive")
  match (integrityCall (.isExtensible true) (.num 1) : M World.probe Val) state with
  | .throw (.error .type _) _ => pure ()
  | _ => throw (IO.userError "Reflect.isExtensible accepted a primitive")
  match (integrityCall (.preventExtensions true) .undef : M World.probe Val) state with
  | .throw (.error .type _) _ => pure ()
  | _ => throw (IO.userError "Reflect.preventExtensions accepted a primitive")

end
