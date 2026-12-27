module

import CoreJS.Machine.Basic

public section

open CoreJS

private def spreadable (value : Val) : M World.probe Bool := do
  match ← prim (Machine.call 30) .isConcatSpreadable [value] with
  | .bool result => pure result
  | _ => unknown "IsConcatSpreadable returned a non-boolean result"

private def getter (body : List Stmt) : M World.probe Val := do
  .obj <$> alloc
    { proto := some functionProto, props := [],
      code := some (.closure (.mk (.fixed "get") .method false [] body) ⟨[], .undef, none⟩ []) }

private def scenario : M World.probe (List Bool) := do
  let array ← Machine.construct 30 (.host (.intrinsic ⟨"%Array%"⟩)) (.host (.intrinsic ⟨"%Array%"⟩)) [.str "array element"]
  let arrayBrand ← spreadable array

  let plain ← alloc { proto := some objectProto, props := [] }
  let plainBrand ← spreadable (.obj plain)

  let inheritedGetter ← getter [.ret (.num 1)]
  let inheritedPrototype ← alloc { proto := some objectProto, props := [] }
  defineOwn inheritedPrototype (.symbol (.wellKnown .isConcatSpreadable))
    { kind := .accessor (.getter inheritedGetter none), configurable := some true }
  let inherited ← alloc { proto := some inheritedPrototype, props := [] }
  let inheritedBrand ← spreadable (.obj inherited)

  let throwingGetter ← getter [.throw (.str "concat hook")]
  let throwingPrototype ← alloc { proto := some objectProto, props := [] }
  defineOwn throwingPrototype (.symbol (.wellKnown .isConcatSpreadable))
    { kind := .accessor (.getter throwingGetter none), configurable := some true }
  let throwingObject ← alloc { proto := some throwingPrototype, props := [] }
  let throwingBrand ← attempt (spreadable (.obj throwingObject))
  let getterThrew := match throwingBrand with
    | .error (.str "concat hook") => true
    | _ => false

  let overriddenArray ← Machine.construct 30 (.host (.intrinsic ⟨"%Array%"⟩)) (.host (.intrinsic ⟨"%Array%"⟩)) [.str "array element"]
  setProp (Machine.call 30) overriddenArray (.symbol (.wellKnown .isConcatSpreadable)) (.bool false)
  let overriddenBrand ← spreadable overriddenArray

  let primitiveBrand ← spreadable (.num 42)
  let knownSymbol :=
    WellKnownSymbol.ofMember? "isConcatSpreadable" == some .isConcatSpreadable &&
      WellKnownSymbol.inEveryRealm .isConcatSpreadable
  pure [arrayBrand, !plainBrand, inheritedBrand, getterThrew, !overriddenBrand, !primitiveBrand, knownSymbol]

def main : IO Unit := do
  let state := { initialState World.probe 1 [] with region := 1 }
  match scenario state with
  | .ok values _ => IO.println (String.intercalate "\n" (values.map toString))
  | .unknown why _ => throw (IO.userError why.message)
  | .throw _ _ => throw (IO.userError "IsConcatSpreadable scenario unexpectedly threw")
  | .fuel => throw (IO.userError "IsConcatSpreadable scenario exhausted fuel")
  | .violated promise => throw (IO.userError s!"IsConcatSpreadable scenario violated {promise}")

end
