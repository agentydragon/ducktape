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

def mathPI : StableIntrinsic :=
  ⟨"Math.PI", "Math", "window.Math", "PI", .number 0x400921fb54442d18⟩

/-- `Math.PI` read through the unreplaced global `Math`. Unlike `mathPI`, the
property value is ECMAScript semantics (`intrinsicConstant?`); only the binding
is a premise. -/
def standardMathPI : StableIntrinsic :=
  ⟨"unreplaced-Math", "Math", "Math", "PI", .number 0x400921fb54442d18⟩

/-- `Symbol.for` read through the unreplaced global `Symbol`. ECMAScript makes `%Symbol%.for` writable, so both reads
are premised; what a call of the intrinsic returns is ECMAScript semantics (`symbolFor`). -/
def unreplacedSymbol : StableIntrinsic :=
  ⟨"unreplaced-Symbol", "Symbol", "intrinsic.Symbol", "for", .identity "intrinsic.Symbol.for"⟩

def objectDefineProperty : StableIntrinsic :=
  ⟨"Object.defineProperty", "Object", "intrinsic.Object", "defineProperty",
    .identity "intrinsic.Object.defineProperty"⟩

/-- Parse exactly the production contracts used by certification. The returned
premises are still enforced by the caller when selecting a proof strategy. -/
def readContract (j : Lean.Json) : Except String (HostProfile × List StableIntrinsic) := do
  let presets : List (HostProfile × StableIntrinsic) :=
    [(.browserPage, .mathPI), (.ecmascript, .objectDefineProperty)]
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
