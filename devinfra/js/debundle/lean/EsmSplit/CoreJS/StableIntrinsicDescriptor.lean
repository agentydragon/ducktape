module

public import EsmSplit.CoreJS.HostProfile
public import EsmSplit.CoreJS.Move
public import EsmSplit.CoreJS.Runtime.Host.Properties
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Prototype

@[expose] public section

namespace CoreJS

/-- The global binding spelling and the identity its lookup must return. See
[ResolveBinding](https://tc39.es/ecma262/#sec-resolvebinding). -/
structure IntrinsicBinding where
  name : String
  identity : IntrinsicIdentity
  deriving DecidableEq

/-- The key and value required of a read on that receiver. A general property read may
invoke an accessor. See [OrdinaryGet](https://tc39.es/ecma262/#sec-ordinaryget). -/
structure IntrinsicDataProperty where
  key : String
  value : HostValue
  deriving DecidableEq

structure StableIntrinsic where
  id : String
  binding : IntrinsicBinding
  property : IntrinsicDataProperty
  deriving DecidableEq

namespace StableIntrinsic

/-- `Math.PI` read through the unreplaced global `Math`. The property value is
ECMAScript semantics (`intrinsicConstant?`); only the binding is a premise. In a
browser `window.Math` is this global, so no separate browser descriptor exists. -/
def standardMathPI : StableIntrinsic :=
  ⟨"unreplaced-Math", ⟨"Math", .math⟩, ⟨"PI", mathPI⟩⟩

/-- The deployment explicitly promises both the Math binding and its writable method
([Math.min](https://tc39.es/ecma262/#sec-math.min)). -/
def mathMin : StableIntrinsic :=
  ⟨"native-math-min", ⟨"Math", .math⟩, ⟨"min", .identity IntrinsicIdentity.mathMin.handle⟩⟩

/-- `Symbol.for` read through the unreplaced global `Symbol`. ECMAScript makes `%Symbol%.for` writable, so both reads
are premised; what a call of the intrinsic returns is ECMAScript semantics (`symbolFor`). -/
def unreplacedSymbol : StableIntrinsic :=
  ⟨"unreplaced-Symbol", ⟨"Symbol", .symbol⟩, ⟨"for", .identity IntrinsicName.symbolFor⟩⟩

/-- The writable Object.freeze method and the ambient Object binding both
retain their intrinsic identities throughout initialization. -/
def objectFreeze : StableIntrinsic :=
  ⟨"native-object-freeze", ⟨"Object", .object⟩, ⟨"freeze", .identity Object.freezeHandle⟩⟩

def objectDefineProperty : StableIntrinsic :=
  ⟨"Object.defineProperty", ⟨"Object", .object⟩,
    ⟨"defineProperty", .identity Object.definePropertyHandle⟩⟩

def objectDefineProperties : StableIntrinsic :=
  ⟨"Object.defineProperties", ⟨"Object", .object⟩,
    ⟨"defineProperties", .identity Object.definePropertiesHandle⟩⟩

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

end
