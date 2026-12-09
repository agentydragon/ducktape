module

public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Prototype
public import EsmSplit.CoreJS.Runtime.ECMAScript.Collections
public import EsmSplit.CoreJS.Runtime.ECMAScript.Function.Prototypes
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Prototype
public import EsmSplit.CoreJS.Runtime.ECMAScript.RegExpPrototype
public import EsmSplit.CoreJS.Runtime.ECMAScript.TypedArrayPrototypes
public import EsmSplit.CoreJS.Runtime.ECMAScript.Promise.Intrinsics

@[expose] public section

/-! Initial objects for a fresh CoreJS realm. -/

namespace CoreJS

def errorPrototypeFor (constructor : Val) : Obj :=
  { proto := some objectProto,
    props :=
      [("constructor", .data constructor true false true),
        ("name", .data (.str "Error") true false true),
        ("message", .data (.str "") true false true),
        ("toString", .data (.host "Error.prototype.toString") true false true)] }

def errorConstructorFor (prototype : Addr) : Obj :=
  { proto := some functionProto, code := some (.host "%Error%"),
    props :=
      [(.str "length", .data (.num 1) false false true), (.str "name", .data (.str "Error") false false true),
        (.str "prototype", .data (.obj prototype) false false false)] }

/-- The standard own properties of %Error.prototype%. Outside a pinned realm,
its constructor and `toString` remain opaque host functions. -/
def errorPrototype : Obj := errorPrototypeFor (.host "%Error%")

/-- The standard own properties of %Error%. Calling or constructing it uses its opaque host function. -/
def errorConstructorObject : Obj := errorConstructorFor errorProto

/-- Additional own properties in the pinned Chromium realm. -/
def chromiumErrorConstructorObject : Obj :=
  let ctor := errorConstructorFor chromiumErrorProto
  { ctor with props := ctor.props ++ hostMembers "Error" ["captureStackTrace", "isError"] ++
    [(.str "stackTraceLimit", .data (.num 10) true true true)] }

/-- Web IDL legacy constants, installed in the same order on both DOMException objects. -/
def domExceptionConstants : List (PropertyKey × Property) :=
  ["INDEX_SIZE_ERR", "DOMSTRING_SIZE_ERR", "HIERARCHY_REQUEST_ERR", "WRONG_DOCUMENT_ERR",
    "INVALID_CHARACTER_ERR", "NO_DATA_ALLOWED_ERR", "NO_MODIFICATION_ALLOWED_ERR", "NOT_FOUND_ERR",
    "NOT_SUPPORTED_ERR", "INUSE_ATTRIBUTE_ERR", "INVALID_STATE_ERR", "SYNTAX_ERR",
    "INVALID_MODIFICATION_ERR", "NAMESPACE_ERR", "INVALID_ACCESS_ERR", "VALIDATION_ERR",
    "TYPE_MISMATCH_ERR", "SECURITY_ERR", "NETWORK_ERR", "ABORT_ERR", "URL_MISMATCH_ERR",
    "QUOTA_EXCEEDED_ERR", "TIMEOUT_ERR", "INVALID_NODE_TYPE_ERR", "DATA_CLONE_ERR"].zipIdx.map
    fun (key, i) => (.str key, .data (.num (Float.ofNat (i + 1))) false true false)

def domExceptionPrototype : Obj :=
  let getters := ["code", "name", "message"].map fun key =>
    (PropertyKey.str key, Property.accessor (.host s!"get DOMException.prototype.{key}") .undef true true)
  { proto := some chromiumErrorProto,
    props := getters ++ domExceptionConstants ++
      [(PropertyKey.str "constructor", .data (.obj domExceptionConstructor) true false true), stringTag "DOMException"] }

def domExceptionConstructorObject : Obj :=
  { proto := some functionProto, code := some (.host "%DOMException%"),
    props :=
      [(PropertyKey.str "length", Property.data (.num 0) false false true),
        (.str "name", .data (.str "DOMException") false false true),
        (.str "prototype", .data (.obj domExceptionProto) false false false)] ++ domExceptionConstants }

/-- Materialize the reserved slots in the same order used by `realmSlotAddr`. -/
def realmSlotObject : RealmSlot → Obj
  | .objectConstructorLink => { proto := some functionProto, code := some (.host IntrinsicName.object), props := [] }
  | .mapIteratorPrototype => mapIteratorPrototype
  | .errorPrototype => errorPrototype
  | .errorConstructor => errorConstructorObject
  | .globalObject => { proto := none, props := [] }
  | .promisePrototype => Promise.prototype objectProto
  | .collectionPrototype k => collectionPrototype k
  | .chromiumErrorPrototype => errorPrototypeFor (.obj chromiumErrorConstructor)
  | .chromiumErrorConstructor => chromiumErrorConstructorObject
  | .nativeErrorPrototype kind =>
    { proto := some chromiumErrorProto, props := [constructorLink (nativeErrorConstructor kind),
      ("name", .data (.str kind.name) true false true), ("message", .data (.str "") true false true)] }
  | .nativeErrorConstructor kind =>
    { proto := some chromiumErrorConstructor, code := some (.host kind.identity),
      props := nativeFunctionProperties kind.name 1 ++ [fixedProperty "prototype" (.obj (nativeErrorProto kind))] }
  | .domExceptionPrototype => domExceptionPrototype
  | .domExceptionConstructor => domExceptionConstructorObject
  | .integerViewBase => integerViewBaseObject
  | .integerViewBaseConstructor => integerViewBaseConstructorObject
  | .integerViewPrototype kind => integerViewPrototypeObject kind
  | .integerViewConstructor kind => integerViewConstructorObject kind

/-- The intrinsic prototypes, with every member a value of the host. `Function.prototype` is itself callable. -/
def builtins : Array Obj :=
  #[objectPrototype, functionPrototype, arrayPrototype,
      asyncFunctionPrototype, iteratorPrototype, generatorPrototype, generatorFunctionPrototype,
      asyncIteratorPrototype, asyncGeneratorPrototype, asyncGeneratorFunctionPrototype,
      regexpPrototype] ++
    (regexpGetters.map fun (k, g) => regexpGetterObject k g).toArray ++
    #[arrayIteratorPrototype] ++
    (realmSlots.map realmSlotObject).toArray

example : builtins.size = arrayIteratorProto.index + 1 + realmSlots.length := by decide

example : realmSlots.eraseDups.length = realmSlots.length := by decide

example :
    errorProto ≠ errorConstructor ∧ errorProto ≠ globalObject ∧ errorConstructor ≠ globalObject := by
  decide

end CoreJS

end
