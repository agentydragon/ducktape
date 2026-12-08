import EsmSplit.CoreJS.RealmObservations
import EsmSplit.CoreJS.HostPromise
import EsmSplit.CoreJS.TypedArrays

/-! Observations of an ECMAScript realm whose listed bindings and methods have
not been replaced. Method calls still execute in CoreJS. -/

namespace CoreJS.ECMAScriptRealm

private def binding : String → Option String
  | "Symbol" => some StableIntrinsic.unreplacedSymbol.owner
  | "Object" => some "intrinsic.Object"
  | "Array" => some "intrinsic.Array"
  | "RegExp" => some "intrinsic.RegExp"
  | "Error" => some "%Error%"
  | "Promise" => some "%Promise%"
  | name =>
    if ["Date", "Math", "String", "Number", "Proxy", "parseInt", "encodeURIComponent"].contains name ||
        (TypedArrays.Kind.ofName? name).isSome then some name
    else (CollectionKind.all.find? (fun k => k.global == name)).map CollectionKind.identity

private def members : List (String × List String) :=
  [("intrinsic.Object", ["assign", "create", "defineProperty", "is", "getOwnPropertyDescriptor",
      "getOwnPropertyNames", "getPrototypeOf", "keys", "values", "prototype"]),
   ("intrinsic.Array", ["isArray", "prototype"])]

private def read : HostRef → Option HostValue
  | .binding n => (binding n).map .identity
  | .property "intrinsic.Symbol" "for" => some StableIntrinsic.unreplacedSymbol.value
  | .property "Symbol" k => do
    guard (["replace", "split", "isConcatSpreadable"].contains k)
    return .identity s!"Symbol.{k}"
  | .property "Date" "now" => some (.identity "Date.now")
  | .property "Math" "PI" => intrinsicConstant? "Math" "PI"
  | .property "Math" "LN2" => some (.number 0x3fe62e42fefa39ef)
  | .property "Math" "clz32" => some (.identity "Math.clz32")
  | .property "String.fromCharCode" "apply" | .property "intrinsic.Object.assign" "apply" =>
    some (.identity "Function.prototype.apply")
  | .property "Object.prototype.hasOwnProperty" "call" => some (.identity "Function.prototype.call")
  | .property owner key => do
    guard (((members.lookup owner).getD []).contains key)
    return .identity s!"{owner}.{key}"
  | _ => none

private def hostTypeof (id : String) : Option String := do
  guard (["intrinsic.Symbol", "intrinsic.Symbol.for", "Proxy", "%Error%", "%Promise%",
    "Array.prototype.at", "Math.clz32", "intrinsic.Object.is", "intrinsic.Object.assign",
    "Error.isError", "Error.prototype.toString"].contains id ||
    (CollectionKind.ofIdentity? id).isSome || (TypedArrays.Kind.ofName? id).isSome)
  return "function"

def observations : RealmObservations where
  read := read
  hostTypeof := hostTypeof
  globalTypeof := fun n => (binding n).bind hostTypeof

/-- The language-level promise follows from the selected stable reads alone. -/
theorem standardGlobals {w : World}
    (stable : ∀ {ref value}, observations.read ref = some value → w.StableRead ref value) :
    HostPromise.standardGlobals.Satisfied w := by
  refine ⟨⟨stable (by rfl), fun _ => stable (by rfl)⟩,
    ⟨stable (by rfl), fun _ => stable (by rfl)⟩, ?_⟩
  intro k _
  cases k <;> exact stable (by rfl)

end CoreJS.ECMAScriptRealm
