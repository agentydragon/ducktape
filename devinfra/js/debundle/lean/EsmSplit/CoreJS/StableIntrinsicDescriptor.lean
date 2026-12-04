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
  ⟨"Math.PI@1", "Math", "window.Math", "PI", .number 0x400921fb54442d18⟩

def objectDefineProperty : StableIntrinsic :=
  ⟨"Object.defineProperty@1", "Object", "intrinsic.Object", "defineProperty",
    .identity "intrinsic.Object.defineProperty"⟩

/-- The stable intrinsic that each named host contract offers. -/
def presets : List (HostProfile × StableIntrinsic) :=
  [(.browserPage, .mathPI), (.ecmascript, .objectDefineProperty)]

/-- Parse exactly the production contracts used by certification. The returned
premises are still enforced by the caller when selecting a proof strategy. -/
def readContract (j : Lean.Json) : Except String (HostProfile × List StableIntrinsic) := do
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
