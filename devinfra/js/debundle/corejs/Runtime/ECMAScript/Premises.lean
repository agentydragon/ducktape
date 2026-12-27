module

public import CoreJS.HostContract.Premises
public import CoreJS.Runtime.ECMAScript.Array.Prototype
public import CoreJS.Runtime.ECMAScript.Collections.Intrinsics
public import CoreJS.Runtime.ECMAScript.Error.Basic
public import CoreJS.Runtime.ECMAScript.Function.Prototypes
public import CoreJS.Runtime.ECMAScript.Object.Prototype
public import CoreJS.Runtime.ECMAScript.Promise.Intrinsics
public import CoreJS.Runtime.ECMAScript.Symbol
public import CoreJS.Runtime.ECMAScript.TypedArrays.Prototypes

@[expose] public section

namespace CoreJS.HostPremises

/-- The ECMAScript bindings observed during initialization. Window aliases
and host promises select from the same binding-to-value mapping. -/
def ecmascriptBindings : List (String × HostIdentity) :=
  (["Object", "Array", "RegExp", "Symbol", "Math", "Reflect", "Function", "Error", "Promise", "FinalizationRegistry",
      "Date", "String", "Number", "Proxy", "parseFloat", "parseInt", "encodeURIComponent"] ++
    CollectionKind.all.map (·.global) ++ IntegerViewKind.all.map (·.name)).map
    fun name => (name, IntrinsicName.ofPath name)

/-- The isolated realm exposes its global this value through the writable
globalThis binding and its standard constructors through ordinary global
object properties. These reads need evidence separate from identifier reads. -/
def ecmascriptGlobal : HostPremises :=
  { typeofIdentities := [(.embedder "globalThis", .object)]
    refs := (.binding "globalThis", .identity (.embedder "globalThis")) ::
      (.property Symbol.prototypeHandle "toString", .identity Symbol.toStringHandle) ::
      (.property Symbol.prototypeHandle "valueOf", .identity Symbol.valueOfHandle) ::
      (("globalThis", .embedder "globalThis") :: ecmascriptBindings).map fun (key, id) =>
        (.property (.embedder "globalThis") key, .identity id) }

def mapIteratorFunctions : List HostIdentity :=
  [Collection.mapPrototypeValuesHandle, Collection.mapIteratorPrototypeNextHandle, Iterator.prototypeIteratorHandle]

/-- A member read is separate evidence from the identity of its owner. -/
def member (owner : HostIdentity) (key : String) (handle : HostIdentity) : HostRef × HostValue :=
  (.property owner key, .identity handle)

/-- The ECMAScript premise's observations of inherited Function.prototype methods. -/
def inheritedFunctionReads : List (HostRef × HostValue) :=
  [member IntrinsicName.object "toString" IntrinsicName.functionPrototypeToString,
   member IntrinsicName.stringFromCharCode "apply" Function.prototypeApplyHandle,
   member Object.assignHandle "apply" Function.prototypeApplyHandle,
   member Object.setPrototypeOfHandle "bind" Function.prototypeBindHandle,
   member IntrinsicName.arrayPrototypeSlice "call" Function.prototypeCallHandle,
   member Object.prototypeHasOwnPropertyHandle "call" Function.prototypeCallHandle]

/-- Separate observations installed only by their respective worlds. -/
def arrayValuesCall := member (.intrinsic ⟨"%Array.prototype.values%"⟩) "call" Function.prototypeCallHandle
def objectToStringCall := member Object.prototypeToStringHandle "call" Function.prototypeCallHandle

/-- Select a guard on an existing observation. This lookup cannot supply a
missing reply or establish that the receiver lacks an own property. -/
def inheritedFunctionMethod? (owner : HostIdentity) (key : String) : Option Val := do
  let reads := arrayValuesCall :: objectToStringCall :: inheritedFunctionReads
  let .identity handle ← reads.lookup (.property owner key) | none
  return if handle == IntrinsicName.functionPrototypeToString then .obj functionToString else .host handle

def ecmascript : HostPremises := Id.run do
  let members := fun owner (rows : List (String × HostIdentity)) =>
    rows.map fun (key, handle) => member owner key handle
  let fromCharCode := IntrinsicName.stringFromCharCode
  let mathMethods := ["abs", "ceil", "clz32", "floor", "log", "max", "min", "random", "round", "sign"].map fun key =>
    member IntrinsicName.math key (.intrinsic (.member "Math" key))
  return {
    typeofBindings := types .function ["BigInt"]
    typeofIdentities := types .function (mapIteratorFunctions ++ [(.intrinsic ⟨"%Proxy%"⟩),
      Promise.resolve, Promise.reject, Promise.prototypeThen,
      Promise.prototypeCatch, IntrinsicName.finalizationRegistry,
      Array.prototypeAtHandle, IntrinsicName.arrayPrototypeSlice, IntrinsicName.arrayPrototypeReverse,
      IntrinsicName.arrayPrototypeJoin,
      Object.isHandle, Object.assignHandle, Object.setPrototypeOfHandle,
      (.intrinsic ⟨"%String.prototype.match%"⟩), (.intrinsic ⟨"%RegExp.prototype[%Symbol.match%]%"⟩),
      Error.isErrorHandle, Error.prototypeToStringHandle] ++ IntegerViewKind.all.map (.intrinsic ·.identity))
    refs := bindings ecmascriptBindings ++
      [member IntrinsicName.reflect "defineProperty" IntrinsicName.reflectDefineProperty,
       member IntrinsicName.reflect "get" IntrinsicName.reflectGet,
       member IntrinsicName.reflect "set" IntrinsicName.reflectSet,
       member IntrinsicName.reflect "ownKeys" IntrinsicName.reflectOwnKeys,
       member IntrinsicName.reflect "isExtensible" IntrinsicName.reflectIsExtensible,
       member IntrinsicName.reflect "preventExtensions" IntrinsicName.reflectPreventExtensions,
       member IntrinsicName.symbol "for" IntrinsicName.symbolFor] ++
      members IntrinsicName.object [
        ("assign", Object.assignHandle), ("create", Object.createHandle),
        ("defineProperties", Object.definePropertiesHandle), ("defineProperty", Object.definePropertyHandle),
        ("hasOwn", Object.hasOwnHandle), ("is", Object.isHandle),
        ("isExtensible", Object.isExtensibleHandle), ("isFrozen", Object.isFrozenHandle),
        ("isSealed", Object.isSealedHandle), ("preventExtensions", Object.preventExtensionsHandle),
        ("seal", Object.sealHandle),
        ("getOwnPropertyDescriptor", (.intrinsic (.member "Object" "getOwnPropertyDescriptor"))),
        ("getOwnPropertyDescriptors", Object.getOwnPropertyDescriptorsHandle),
        ("getOwnPropertyNames", Object.getOwnPropertyNamesHandle),
        ("getOwnPropertySymbols", Object.getOwnPropertySymbolsHandle),
        ("getPrototypeOf", (.intrinsic (.member "Object" "getPrototypeOf"))),
        ("entries", (.intrinsic (.member "Object" "entries"))), ("keys", (.intrinsic (.member "Object" "keys"))),
        ("setPrototypeOf", Object.setPrototypeOfHandle), ("values", (.intrinsic (.member "Object" "values"))),
        ("prototype", Object.prototypeHandle)] ++
      members IntrinsicName.array [("isArray", Array.isArrayHandle), ("prototype", Array.prototypeHandle)] ++
      [member Error.identity "prototype" Error.prototypeHandle] ++
      [member IntrinsicName.function "prototype" Function.prototypeHandle] ++
      members Promise.identity [("resolve", Promise.resolve), ("reject", Promise.reject)] ++
      members IntrinsicName.symbol
        ([.replace, .split, .isConcatSpreadable].map fun (sym : WellKnownSymbol) => (sym.member, HostIdentity.intrinsic ⟨sym.identity⟩)) ++
      [member (.intrinsic ⟨"%Date%"⟩) "now" IntrinsicName.dateNow] ++
      mathMethods ++
      [(.property IntrinsicName.math "LN2", .number 0x3fe62e42fefa39ef),
       member (.intrinsic ⟨"%String%"⟩) "fromCharCode" fromCharCode,
       (.property Object.setPrototypeOfHandle "length", .number 0x4000000000000000)] ++
      inheritedFunctionReads }

end CoreJS.HostPremises

end
