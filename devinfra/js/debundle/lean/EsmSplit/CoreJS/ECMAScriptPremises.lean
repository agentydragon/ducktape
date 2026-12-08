module

public import EsmSplit.CoreJS.HostProfile

@[expose] public section

namespace CoreJS.HostPremises

/-- Observe a built-in's members by receiver identity. Some host handles, such
as the existing String constructor handle, use an unbracketed encoding. -/
def intrinsicMembers (path : String) (keys : List String) (receiver : IntrinsicIdentity := .ofPath path) :
    List (HostRef × HostValue) :=
  keys.map fun key => (.property receiver.handle key, .identity (IntrinsicIdentity.staticMethod path key).handle)

def methods (owner : String) (keys : List String) : List (HostRef × HostValue) :=
  keys.map fun k => (.property owner k, .identity s!"{owner}.{k}")

def typedArrays := IntegerViewKind.all.map IntegerViewKind.name

/-- The ECMAScript bindings observed during initialization. Window aliases
and host promises select from the same binding-to-value mapping. -/
def ecmascriptBindings : List (String × String) :=
  [("Object", IntrinsicName.object), ("Array", IntrinsicName.array), ("RegExp", IntrinsicName.regExp),
   ("Symbol", IntrinsicName.symbol), ("Math", IntrinsicName.math), ("Error", "%Error%"), ("Promise", "%Promise%")] ++
  CollectionKind.all.map (fun k => (k.global, k.identity)) ++
  sameNames ["Date", "String", "Number", "Proxy", "parseInt", "encodeURIComponent"] ++
  typedArrays.map (fun name => (name, IntrinsicName.ofPath name))

/-- Additional static methods observed in a deployment with the original data
properties. ECMA-262 makes these properties writable and configurable. The
deployment opts into their values independently of the global binding reads.
[Properties of the Object constructor](https://tc39.es/ecma262/#sec-properties-of-the-object-constructor),
[Math](https://tc39.es/ecma262/#sec-function-properties-of-the-math-object),
[String](https://tc39.es/ecma262/#sec-properties-of-the-string-constructor). -/
def nativeStaticMethods : HostPremises where
  refs := intrinsicMembers "Object" ["setPrototypeOf"] ++
    intrinsicMembers "Math" ["floor", "log", "max", "min", "random", "round"] ++
    intrinsicMembers "String" ["fromCharCode"] ⟨"String"⟩

def ecmascript : HostPremises := Id.run do
  let types := fun (names : List String) => names.map fun n => (n, TypeofTag.function.text)
  return {
    typeofBindings := types ["BigInt"]
    typeofIdentities := types (["Proxy", "%Error%", "%Promise%",
      "Array.prototype.at", "%Math.clz32%", "%Object.is%", "%Object.assign%",
      "Error.isError", "Error.prototype.toString"] ++ typedArrays.map IntrinsicName.ofPath)
    refs := bindings ecmascriptBindings ++ intrinsicMembers "Symbol" ["for"] ++
      intrinsicMembers "Object" ["assign", "create", "defineProperty", "is", "getOwnPropertyDescriptor",
        "getOwnPropertyNames", "getOwnPropertySymbols", "getPrototypeOf", "keys", "values", "prototype"] ++
      intrinsicMembers "Array" ["isArray", "prototype"] ++
      intrinsicMembers "Error" ["prototype"] ++
      methods "Symbol" ["replace", "split", "isConcatSpreadable"] ++ methods "Date" ["now"] ++ intrinsicMembers "Math" ["clz32"] ++
      [(.property IntrinsicName.math "LN2", .number 0x3fe62e42fefa39ef),
       (.property "%String.fromCharCode%" "apply", .identity "Function.prototype.apply"),
       (.property "%Object.assign%" "apply", .identity "Function.prototype.apply"),
       (.property "Object.prototype.hasOwnProperty" "call", .identity "Function.prototype.call")] }

end CoreJS.HostPremises

end
