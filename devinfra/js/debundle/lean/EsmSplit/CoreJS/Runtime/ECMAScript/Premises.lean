module

public import EsmSplit.CoreJS.HostProfile
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Prototype
public import EsmSplit.CoreJS.Runtime.ECMAScript.Collections
public import EsmSplit.CoreJS.Runtime.ECMAScript.Error
public import EsmSplit.CoreJS.Runtime.ECMAScript.Function.Prototypes
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Prototype
public import EsmSplit.CoreJS.Runtime.ECMAScript.Promise.Intrinsics
public import EsmSplit.CoreJS.Runtime.ECMAScript.TypedArrayPrototypes

@[expose] public section

namespace CoreJS.HostPremises

/-- Record the result of looking up a member. Knowing the owner does not
establish the value of one of its writable properties. -/
private def member (owner key handle : String) : HostRef × HostValue :=
  (.property owner key, .identity handle)

private def members (owner : String) (rows : List (String × String)) : List (HostRef × HostValue) :=
  rows.map fun (key, handle) => member owner key handle

/-- The ECMAScript bindings observed during initialization. Window aliases
and host promises select from the same binding-to-value mapping. -/
def ecmascriptBindings : List (String × String) :=
  [("Object", IntrinsicName.object), ("Array", IntrinsicName.array), ("RegExp", IntrinsicName.regExp),
   ("Symbol", IntrinsicName.symbol), ("Math", IntrinsicName.math), ("Reflect", IntrinsicName.reflect),
   ("Function", IntrinsicName.function), ("Error", Error.identity), ("Promise", Promise.identity)] ++
  CollectionKind.all.map (fun k => (k.global, k.identity)) ++
  sameNames ["Date", "String", "Number", "Proxy", "parseFloat", "parseInt", "encodeURIComponent"] ++
  IntegerViewKind.all.map (fun kind => (kind.name, kind.identity))

def mapIteratorFunctions : List String :=
  [Collection.mapPrototypeValuesHandle, Collection.mapIteratorPrototypeNextHandle, Iterator.prototypeIteratorHandle]

def ecmascript : HostPremises := Id.run do
  let types := fun (names : List String) => names.map fun n => (n, TypeofTag.function.text)
  let fromCharCode := (IntrinsicIdentity.staticMethod "String" "fromCharCode").handle
  let mathMethods := ["abs", "clz32", "floor", "log", "max", "min", "random", "round"].map fun key =>
    member IntrinsicName.math key (IntrinsicIdentity.staticMethod "Math" key).handle
  return {
    typeofBindings := types ["BigInt"]
    typeofIdentities := types (mapIteratorFunctions ++ ["Proxy",
      Promise.resolve, Promise.reject, Promise.prototypeThen,
      Promise.prototypeCatch,
      Array.prototypeAtHandle, IntrinsicName.arrayPrototypeSlice, IntrinsicName.arrayPrototypeReverse,
      IntrinsicName.arrayPrototypeJoin,
      Object.isHandle, Object.assignHandle, Object.setPrototypeOfHandle,
      "String.prototype.match", "RegExp.prototype[Symbol.match]",
      Error.isErrorHandle, Error.prototypeToStringHandle] ++ IntegerViewKind.all.map IntegerViewKind.identity)
    refs := bindings ecmascriptBindings ++
      [member IntrinsicName.reflect "ownKeys" IntrinsicName.reflectOwnKeys,
       member IntrinsicName.symbol "for" IntrinsicName.symbolFor] ++
      members IntrinsicName.object [
        ("assign", Object.assignHandle), ("create", Object.createHandle),
        ("defineProperties", Object.definePropertiesHandle), ("defineProperty", Object.definePropertyHandle),
        ("is", Object.isHandle), ("getOwnPropertyDescriptor", IntrinsicName.ofPath "Object.getOwnPropertyDescriptor"),
        ("getOwnPropertyDescriptors", Object.getOwnPropertyDescriptorsHandle),
        ("getOwnPropertyNames", Object.getOwnPropertyNamesHandle),
        ("getOwnPropertySymbols", Object.getOwnPropertySymbolsHandle),
        ("getPrototypeOf", IntrinsicName.ofPath "Object.getPrototypeOf"),
        ("entries", IntrinsicName.ofPath "Object.entries"), ("keys", IntrinsicName.ofPath "Object.keys"),
        ("setPrototypeOf", Object.setPrototypeOfHandle), ("values", IntrinsicName.ofPath "Object.values"),
        ("prototype", Object.prototypeHandle)] ++
      members IntrinsicName.array [("isArray", Array.isArrayHandle), ("prototype", Array.prototypeHandle)] ++
      [member Error.identity "prototype" Error.prototypeHandle] ++
      [member IntrinsicName.function "prototype" Function.prototypeHandle] ++
      members Promise.identity [("resolve", Promise.resolve), ("reject", Promise.reject)] ++
      members "Symbol" [("replace", "Symbol.replace"), ("split", "Symbol.split"),
        ("isConcatSpreadable", "Symbol.isConcatSpreadable")] ++
      [member "Date" "now" "Date.now"] ++
      mathMethods ++
       [member IntrinsicName.object "toString" IntrinsicName.functionPrototypeToString,
        (.property IntrinsicName.math "LN2", .number 0x3fe62e42fefa39ef),
        member "String" "fromCharCode" fromCharCode,
        member fromCharCode "apply" Function.prototypeApplyHandle,
        member Object.assignHandle "apply" Function.prototypeApplyHandle,
        member Object.setPrototypeOfHandle "bind" Function.prototypeBindHandle,
        (.property Object.setPrototypeOfHandle "length", .number 0x4000000000000000),
        member IntrinsicName.arrayPrototypeSlice "call" Function.prototypeCallHandle,
        member Object.prototypeHasOwnPropertyHandle "call" Function.prototypeCallHandle] }

end CoreJS.HostPremises

end
