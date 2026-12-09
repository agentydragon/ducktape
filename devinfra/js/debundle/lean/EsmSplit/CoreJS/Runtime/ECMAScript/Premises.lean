module

public import EsmSplit.CoreJS.HostProfile

@[expose] public section

namespace CoreJS.HostPremises

def intrinsicMethods (path : String) (keys : List String) : List (HostRef × HostValue) :=
  keys.map fun k => (.property (IntrinsicName.ofPath path) k, .identity (IntrinsicName.ofPath s!"{path}.{k}"))

def methods (owner : String) (keys : List String) : List (HostRef × HostValue) :=
  keys.map fun k => (.property owner k, .identity s!"{owner}.{k}")

def typedArrays := IntegerViewKind.all.map IntegerViewKind.name

/-- The ECMAScript bindings observed during initialization. Window aliases
and host promises select from the same binding-to-value mapping. -/
def ecmascriptBindings : List (String × String) :=
  [("Object", IntrinsicName.object), ("Array", IntrinsicName.array), ("RegExp", IntrinsicName.regExp),
   ("Symbol", IntrinsicName.symbol), ("Math", IntrinsicName.math), ("Reflect", IntrinsicName.reflect),
   ("Function", IntrinsicName.function), ("Error", Error.identity), ("Promise", Promise.identity)] ++
  CollectionKind.all.map (fun k => (k.global, k.identity)) ++
  sameNames ["Date", "String", "Number", "Proxy", "parseFloat", "parseInt", "encodeURIComponent"] ++
  typedArrays.map (fun name => (name, IntrinsicName.ofPath name))

def mapIteratorFunctions : List String :=
  [IntrinsicName.mapPrototypeValues, IntrinsicName.mapIteratorPrototypeNext, IntrinsicName.iteratorPrototypeIterator]

def ecmascript : HostPremises := Id.run do
  let types := fun (names : List String) => names.map fun n => (n, TypeofTag.function.text)
  return {
    typeofBindings := types ["BigInt"]
    typeofIdentities := types (mapIteratorFunctions ++ ["Proxy",
      Promise.resolve, Promise.reject, Promise.prototypeThen,
      Promise.prototypeCatch,
      "Array.prototype.at", IntrinsicName.arrayPrototypeSlice, IntrinsicName.arrayPrototypeReverse, IntrinsicName.arrayPrototypeJoin,
      "%Object.is%", "%Object.assign%", IntrinsicName.objectSetPrototypeOf,
      "String.prototype.match", "RegExp.prototype[Symbol.match]",
      "Error.isError", "Error.prototype.toString"] ++ typedArrays.map IntrinsicName.ofPath)
    refs := bindings ecmascriptBindings ++ intrinsicMethods "Reflect" ["ownKeys"] ++
      intrinsicMethods "Symbol" ["for"] ++
      intrinsicMethods "Object" ["assign", "create", "defineProperties", "defineProperty", "is", "getOwnPropertyDescriptor",
        "getOwnPropertyDescriptors", "getOwnPropertyNames", "getOwnPropertySymbols", "getPrototypeOf",
        "entries", "keys", "setPrototypeOf", "values", "prototype"] ++
      intrinsicMethods "Array" ["isArray", "prototype"] ++
      intrinsicMethods "Error" ["prototype"] ++ intrinsicMethods "Function" ["prototype"] ++
      intrinsicMethods "Promise" ["resolve", "reject"] ++
      methods "Symbol" ["replace", "split", "isConcatSpreadable"] ++ methods "Date" ["now"] ++
      intrinsicMethods "Math" ["abs", "clz32", "floor", "log", "max", "min", "random", "round"] ++
      [(.property IntrinsicName.object "toString", .identity IntrinsicName.functionPrototypeToString),
       (.property IntrinsicName.math "LN2", .number 0x3fe62e42fefa39ef),
       (.property "String" "fromCharCode", .identity (IntrinsicIdentity.staticMethod "String" "fromCharCode").handle),
       (.property "%String.fromCharCode%" "apply", .identity "Function.prototype.apply"),
       (.property "%Object.assign%" "apply", .identity "Function.prototype.apply"),
       (.property IntrinsicName.objectSetPrototypeOf "bind", .identity "Function.prototype.bind"),
       (.property IntrinsicName.objectSetPrototypeOf "length", .number 0x4000000000000000),
       (.property IntrinsicName.arrayPrototypeSlice "call", .identity "Function.prototype.call"),
       (.property "Object.prototype.hasOwnProperty" "call", .identity "Function.prototype.call")] }

end CoreJS.HostPremises

end
