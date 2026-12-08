import EsmSplit.CoreJS.HostProfile

namespace CoreJS.HostPremises

private def intrinsicMethods (path : String) (keys : List String) : List (HostRef × HostValue) :=
  keys.map fun k => (.property (IntrinsicName.ofPath path) k, .identity (IntrinsicName.ofPath s!"{path}.{k}"))

private def methods (owner : String) (keys : List String) : List (HostRef × HostValue) :=
  keys.map fun k => (.property owner k, .identity s!"{owner}.{k}")

private def typedArrays := ["Uint8Array", "Uint16Array", "Int32Array", "Uint32Array"]

/-- The ECMAScript bindings observed during initialization. Window aliases
and host promises select from the same binding-to-value mapping. -/
def ecmascriptBindings : List (String × String) :=
  [("Object", IntrinsicName.object), ("Array", IntrinsicName.array), ("RegExp", IntrinsicName.regExp),
   ("Symbol", IntrinsicName.symbol), ("Math", IntrinsicName.math), ("Error", "%Error%"), ("Promise", "%Promise%")] ++
  CollectionKind.all.map (fun k => (k.global, k.identity)) ++
  sameNames (["Date", "String", "Number", "Proxy", "parseInt", "encodeURIComponent"] ++ typedArrays)

def ecmascript : HostPremises := Id.run do
  let types := fun (names : List String) => names.map fun n => (n, TypeofTag.function.text)
  return {
    typeofIdentities := types (["Proxy", "%Error%", "%Promise%",
      "Array.prototype.at", "Math.clz32", "%Object.is%", "%Object.assign%",
      "Error.isError", "Error.prototype.toString"] ++ typedArrays)
    refs := bindings ecmascriptBindings ++ intrinsicMethods "Symbol" ["for"] ++
      intrinsicMethods "Object" ["assign", "create", "defineProperty", "is", "getOwnPropertyDescriptor",
        "getOwnPropertyNames", "getPrototypeOf", "keys", "values", "prototype"] ++
      intrinsicMethods "Array" ["isArray", "prototype"] ++
      methods "Symbol" ["replace", "split", "isConcatSpreadable"] ++ methods "Date" ["now"] ++ methods IntrinsicName.math ["clz32"] ++
      [(.property IntrinsicName.math "LN2", .number 0x3fe62e42fefa39ef),
       (.property "String.fromCharCode" "apply", .identity "Function.prototype.apply"),
       (.property "%Object.assign%" "apply", .identity "Function.prototype.apply"),
       (.property "Object.prototype.hasOwnProperty" "call", .identity "Function.prototype.call")] }

end CoreJS.HostPremises
