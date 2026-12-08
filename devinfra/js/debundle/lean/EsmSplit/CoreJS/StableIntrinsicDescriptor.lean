import EsmSplit.CoreJS.HostProfile
import EsmSplit.CoreJS.Move

namespace CoreJS

/-- A stable global binding and one stable data property of its receiver. -/
structure StableIntrinsic where
  id : String
  binding : String
  owner : String
  key : String
  value : HostValue
  deriving DecidableEq

namespace StableIntrinsic

/-- `Math.PI` read through the unreplaced global `Math`. The property value is
ECMAScript semantics (`intrinsicConstant?`); only the binding is a premise. In a
browser `window.Math` is this global, so no separate browser descriptor exists. -/
def standardMathPI : StableIntrinsic :=
  ⟨"unreplaced-Math", "Math", IntrinsicName.math, "PI", .number 0x400921fb54442d18⟩

/-- `Symbol.for` read through the unreplaced global `Symbol`. ECMAScript makes `%Symbol%.for` writable, so both reads
are premised; what a call of the intrinsic returns is ECMAScript semantics (`symbolFor`). -/
def unreplacedSymbol : StableIntrinsic :=
  ⟨"unreplaced-Symbol", "Symbol", IntrinsicName.symbol, "for", .identity IntrinsicName.symbolFor⟩

/-- The writable Object.freeze method and the ambient Object binding both
retain their intrinsic identities throughout initialization. -/
def objectFreeze : StableIntrinsic :=
  ⟨"native-object-freeze", "Object", IntrinsicName.object, "freeze", .identity IntrinsicName.objectFreeze⟩

def objectDefineProperty : StableIntrinsic :=
  ⟨"Object.defineProperty", "Object", IntrinsicName.object, "defineProperty",
    .identity "%Object.defineProperty%"⟩

def objectDefineProperties : StableIntrinsic :=
  ⟨"Object.defineProperties", "Object", IntrinsicName.object, "defineProperties",
    .identity IntrinsicName.objectDefineProperties⟩

/-- Parse exactly the production contracts used by certification. The returned
premises are still enforced by the caller when selecting a proof strategy. -/
def readContract (j : Lean.Json) : Except String (HostProfile × List StableIntrinsic) := do
  let presets : List (HostProfile × StableIntrinsic) :=
    [(.ecmascript, .objectDefineProperty)]
  match
    presets.find?
      (fun (p, d) =>
        j ==
          Lean.Json.mkObj
            [("profile", Lean.toJson p.label), ("stableIntrinsicValues", Lean.toJson [d.id])]) with
  | some (p, d) =>
    return (p, [d])
  | none =>
    return (← HostProfile.read j, [])

end StableIntrinsic

end CoreJS
