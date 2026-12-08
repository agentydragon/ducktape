import EsmSplit.CoreJS.HostProfile

namespace CoreJS.HostPremises

private def intrinsicMethods (path : String) (keys : List String) : List (HostRef × HostValue) :=
  keys.map fun k => (.property (IntrinsicName.ofPath path) k, .identity (IntrinsicName.ofPath s!"{path}.{k}"))

private def methods (owner : String) (keys : List String) : List (HostRef × HostValue) :=
  keys.map fun k => (.property owner k, .identity s!"{owner}.{k}")

/-- Additional observations in an unreplaced ECMAScript realm. The Symbol,
Math and collection binding reads already come from `standard-globals`. -/
def ecmascriptStartup : HostPremises := Id.run do
  let arrays := ["Uint8Array", "Uint16Array", "Int32Array", "Uint32Array"]
  let types := fun (names : List String) => names.map fun n => (n, TypeofTag.function.text)
  return {
    typeofIdentities := types (["Proxy", "%Error%", "%Promise%",
      "Array.prototype.at", "Math.clz32", "%Object.is%", "%Object.assign%",
      "Error.isError", "Error.prototype.toString"] ++ arrays)
    refs := bindings ([("Object", IntrinsicName.object), ("Array", IntrinsicName.array), ("RegExp", IntrinsicName.regExp),
      ("Error", "%Error%"), ("Promise", "%Promise%")] ++ sameNames
      (["Date", "String", "Number", "Proxy", "parseInt", "encodeURIComponent"] ++ arrays)) ++
      intrinsicMethods "Object" ["assign", "create", "defineProperty", "is", "getOwnPropertyDescriptor",
        "getOwnPropertyNames", "getPrototypeOf", "keys", "values", "prototype"] ++
      intrinsicMethods "Array" ["isArray", "prototype"] ++
      methods "Symbol" ["replace", "split", "isConcatSpreadable"] ++ methods "Date" ["now"] ++ methods IntrinsicName.math ["clz32"] ++
      [(.property IntrinsicName.math "LN2", .number 0x3fe62e42fefa39ef),
       (.property "String.fromCharCode" "apply", .identity "Function.prototype.apply"),
       (.property "%Object.assign%" "apply", .identity "Function.prototype.apply"),
       (.property "Object.prototype.hasOwnProperty" "call", .identity "Function.prototype.call")] }

end CoreJS.HostPremises
