module

public import EsmSplit.CoreJS.ObjectModel
public import EsmSplit.CoreJS.Runtime.ECMAScript.Promise
public import EsmSplit.CoreJS.Runtime.ECMAScript.Error
public import EsmSplit.CoreJS.Runtime.Web.Error
public import EsmSplit.CoreJS.Runtime.Web.DOMException

@[expose] public section

/-! Reserved addresses and initial objects for a fresh CoreJS realm. -/

namespace CoreJS

/-- The ordinary-object root in the initial realm heap. -/
def objectProto : Addr :=
  ⟨0, 0⟩

def functionProto : Addr :=
  ⟨0, 1⟩

def arrayProto : Addr :=
  ⟨0, 2⟩

def asyncFunctionProto : Addr :=
  ⟨0, 3⟩

def iteratorProto : Addr :=
  ⟨0, 4⟩

def generatorProto : Addr :=
  ⟨0, 5⟩

def generatorFunctionProto : Addr :=
  ⟨0, 6⟩

def asyncIteratorProto : Addr :=
  ⟨0, 7⟩

def asyncGeneratorProto : Addr :=
  ⟨0, 8⟩

def asyncGeneratorFunctionProto : Addr :=
  ⟨0, 9⟩

def regexpProto : Addr :=
  ⟨0, 10⟩

def FuncKind.hasOwnPrototype : FuncKind → Bool
  | .normal | .generator | .asyncGenerator => true
  | _ => false

def FuncKind.instanceProto : FuncKind → Addr
  | .generator => generatorProto
  | .asyncGenerator => asyncGeneratorProto
  | _ => objectProto

def Func.intrinsicProto (f : Func) : Addr :=
  if f.kind.isAsync then asyncFunctionProto
  else
    if f.kind == .asyncGenerator then asyncGeneratorFunctionProto
    else if f.kind == .generator then generatorFunctionProto else functionProto

/-- The string-keyed members of `Object.prototype`. A program reads one from any object that has no property of that name. -/
def objectProtoMethods : List String :=
  ["__defineGetter__", "__defineSetter__", "hasOwnProperty", "__lookupGetter__",
    "__lookupSetter__", "isPrototypeOf", "propertyIsEnumerable", "toString", "valueOf",
    "toLocaleString"]

def arrayProtoMethods : List String :=
  ["at", "concat", "copyWithin", "fill", "find", "findIndex", "findLast",
    "findLastIndex", "lastIndexOf", "pop", "push", "reverse", "shift", "unshift", "slice", "sort",
    "splice", "includes", "indexOf", "join", "keys", "entries", "values", "forEach", "filter",
    "flat", "flatMap", "map", "every", "some", "reduce", "reduceRight", "toReversed", "toSorted",
    "toSpliced", "with", "toLocaleString", "toString"]

def hostAccessor (owner k : String) : PropertyKey × Property :=
  (.str k, .accessor (.host s!"get {owner}.{k}") (.host s!"set {owner}.{k}") false true)

def hostIterator (name : String) : PropertyKey × Property :=
  (.wellKnownSymbol .iterator, .data (.host name) true false true)

/-- Own properties of %AsyncFunction.prototype%. -/
def asyncFunctionPrototype : Obj :=
  { proto := some functionProto,
    props :=
      [("constructor", .data (.host "AsyncFunction") false false true), stringTag "AsyncFunction"] }

def hostTagAccessor : PropertyKey × Property :=
  (.wellKnownSymbol .toStringTag,
    .accessor (.host "get Iterator.prototype[Symbol.toStringTag]")
      (.host "set Iterator.prototype[Symbol.toStringTag]") false true)

/-- The modeled properties on the synchronous generator prototype chain. -/
def iteratorPrototype : Obj :=
  { proto := some objectProto,
    props :=
      [hostAccessor "Iterator.prototype" "constructor"] ++
        hostMembers "Iterator.prototype"
          ["reduce", "toArray", "forEach", "some", "every", "find", "map", "filter", "take", "drop",
            "flatMap"] ++
        [hostIterator IntrinsicName.iteratorPrototypeIterator, hostTagAccessor] }

def generatorBase (parent fn : Addr) (brand : String) : Obj :=
  { proto := some parent,
    props :=
      [(PropertyKey.str "constructor", Property.data (.obj fn) false false true)] ++
        hostMembers (brand ++ ".prototype") ["next", "return", "throw"] ++
        [stringTag brand] }

def generatorFunctionBase (parent : Addr) (name : String) : Obj :=
  { proto := some functionProto,
    props :=
      [("prototype", .data (.obj parent) false false true),
        ("constructor", .data (.host name) false false true), stringTag name] }

def generatorPrototype :=
  generatorBase iteratorProto generatorFunctionProto "Generator"

def generatorFunctionPrototype :=
  generatorFunctionBase generatorProto "GeneratorFunction"

def asyncIteratorPrototype : Obj :=
  { proto := some objectProto, props := [] }

def asyncGeneratorPrototype :=
  generatorBase asyncIteratorProto asyncGeneratorFunctionProto "AsyncGenerator"

def asyncGeneratorFunctionPrototype :=
  generatorFunctionBase asyncGeneratorProto "AsyncGeneratorFunction"

/-- Getters in the string-key order of the modeled realm. Their function objects
follow %RegExp.prototype% in the intrinsic heap. -/
def regexpGetters : List (String × RegExpGetter) :=
  [("dotAll", .flag 's'), ("flags", .flags), ("global", .flag 'g'), ("hasIndices", .flag 'd'),
    ("ignoreCase", .flag 'i'), ("multiline", .flag 'm'), ("source", .source), ("sticky", .flag 'y'),
    ("unicode", .flag 'u'), ("unicodeSets", .flag 'v')]

def arrayIteratorProto : Addr :=
  ⟨0, regexpProto.index + 1 + regexpGetters.length⟩

/-- Slots reserved after the existing prototype objects. The global object is host-owned. -/
inductive RealmSlot where
  | errorPrototype
  | errorConstructor
  | globalObject
  | promisePrototype
  | collectionPrototype (k : CollectionKind)
  | chromiumErrorPrototype
  | chromiumErrorConstructor
  | domExceptionPrototype
  | domExceptionConstructor
  | integerViewBase
  | integerViewBaseConstructor
  | integerViewPrototype (kind : IntegerViewKind)
  | integerViewConstructor (kind : IntegerViewKind)
  | nativeErrorPrototype (kind : NativeErrorKind)
  | nativeErrorConstructor (kind : NativeErrorKind)
  | mapIteratorPrototype
  | objectConstructorLink
  deriving DecidableEq, BEq, Repr

/-- The same ordered list determines addresses and materializes the corresponding objects. -/
def realmSlots : List RealmSlot :=
  [.errorPrototype, .errorConstructor, .globalObject, .promisePrototype] ++
    CollectionKind.all.map .collectionPrototype ++
    [.chromiumErrorPrototype, .chromiumErrorConstructor, .domExceptionPrototype, .domExceptionConstructor,
      .integerViewBase, .integerViewBaseConstructor] ++
    IntegerViewKind.all.map .integerViewPrototype ++ IntegerViewKind.all.map .integerViewConstructor ++
    NativeErrorKind.all.map .nativeErrorPrototype ++ NativeErrorKind.all.map .nativeErrorConstructor ++ [.mapIteratorPrototype, .objectConstructorLink]

def realmSlotAddr (slot : RealmSlot) (_present : realmSlots.contains slot = true) : Addr :=
  ⟨0, arrayIteratorProto.index + 1 + realmSlots.idxOf slot⟩

def integerViewBase : Addr := realmSlotAddr .integerViewBase (by decide)

def integerViewBaseConstructor : Addr := realmSlotAddr .integerViewBaseConstructor (by decide)

def integerViewProto (kind : IntegerViewKind) : Addr :=
  realmSlotAddr (.integerViewPrototype kind) (by cases kind <;> decide)

def integerViewConstructor (kind : IntegerViewKind) : Addr :=
  realmSlotAddr (.integerViewConstructor kind) (by cases kind <;> decide)

def errorProto : Addr :=
  realmSlotAddr .errorPrototype (by decide)

def errorConstructor : Addr :=
  realmSlotAddr .errorConstructor (by decide)

/-- An empty synthetic global object. Hosts must supply a complete snapshot before use. -/
def globalObject : Addr :=
  realmSlotAddr .globalObject (by decide)

def promiseProto : Addr :=
  realmSlotAddr .promisePrototype (by decide)

def collectionProto (k : CollectionKind) : Addr :=
  realmSlotAddr (.collectionPrototype k) (by cases k <;> decide)

def chromiumErrorProto : Addr :=
  realmSlotAddr .chromiumErrorPrototype (by decide)

def chromiumErrorConstructor : Addr :=
  realmSlotAddr .chromiumErrorConstructor (by decide)

def nativeErrorProto (kind : NativeErrorKind) : Addr :=
  realmSlotAddr (.nativeErrorPrototype kind) (by cases kind <;> decide)

def nativeErrorConstructor (kind : NativeErrorKind) : Addr :=
  realmSlotAddr (.nativeErrorConstructor kind) (by cases kind <;> decide)

def domExceptionProto : Addr :=
  realmSlotAddr .domExceptionPrototype (by decide)

def domExceptionConstructor : Addr :=
  realmSlotAddr .domExceptionConstructor (by decide)

/-- A prototype-chain link to the host-owned %Object% constructor.
The slot carries the constructor identity while its properties stay host-owned. -/
def objectConstructorLink : Addr := realmSlotAddr .objectConstructorLink (by decide)

/-- Decode a prototype link when JavaScript observes the parent value. -/
def prototypeValue (parent : Addr) : Val :=
  if parent == objectConstructorLink then .host IntrinsicName.object else .obj parent

def mapIteratorProto : Addr := realmSlotAddr .mapIteratorPrototype (by decide)

def arrayIteratorPrototype : Obj :=
  { proto := some iteratorProto,
    props := hostMembers "ArrayIterator.prototype" ["next"] ++ [stringTag "Array Iterator"] }

def regexpPrototype : Obj :=
  let getters :=
    regexpGetters.zipIdx.map fun ((name, _), i) =>
      (PropertyKey.str name,
        Property.accessor (.obj ⟨0, regexpProto.index + 1 + i⟩) .undef false true)
  { proto := some objectProto,
    props :=
      [intrinsicLink "constructor" .regExp] ++ hostMembers "RegExp.prototype" ["exec"] ++ getters ++
        hostMembers "RegExp.prototype" ["compile", "toString", "test"] ++
        [(.wellKnownSymbol .replace,
            .data (.host "RegExp.prototype[Symbol.replace]") true false true)] }

def regexpGetterObject (name : String) (getter : RegExpGetter) : Obj :=
  let label := "get " ++ name
  let f := Func.mk (.fixed label) .method false [] [.ret (.prim (.regExpGet getter) [.this])]
  { proto := some functionProto, code := some (.closure f ⟨[], .undef, none⟩ []),
    props :=
      [("length", .data (.num 0) false false true), ("name", .data (.str label) false false true)] }

/-- An intrinsic collection prototype (ECMA-262 § 24.1.3, 24.2.4, 24.3.3, 24.4.3).
Every method is a host value; `size` has no setter. `Map.prototype[@@iterator]`
is `entries`, and `Set.prototype.keys` and `[@@iterator]` are `values`. -/
def collectionPrototype (k : CollectionKind) : Obj :=
  let owner := k.global ++ ".prototype"
  let size : PropertyKey × Property :=
    ("size", .accessor (.host s!"get {owner}.size") .undef false true)
  let members :=
    match k with
    | .map =>
      hostMembers owner ["clear", "delete", "entries", "forEach", "get", "has", "keys", "set"] ++
        [size] ++ [intrinsicLink "values" ⟨IntrinsicName.mapPrototypeValues⟩, hostIterator "Map.prototype.entries"]
    | .set =>
      hostMembers owner
          ["add", "clear", "delete", "difference", "entries", "forEach", "has", "intersection",
            "isDisjointFrom", "isSubsetOf", "isSupersetOf"] ++
        [(PropertyKey.str "keys", Property.data (.host "Set.prototype.values") true false true),
          size] ++
        hostMembers owner ["symmetricDifference", "union", "values"] ++
        [hostIterator "Set.prototype.values"]
    | .weakMap => hostMembers owner ["delete", "get", "has", "set"]
    | .weakSet => hostMembers owner ["add", "delete", "has"]
  { proto := some objectProto,
    props :=
      (PropertyKey.str "constructor", Property.data (.host k.identity) true false true) ::
        (members ++ [stringTag k.global]) }

def fixedProperty (key : PropertyKey) (value : Val) : PropertyKey × Property :=
  (key, .data value false false false)

def constructorLink (addr : Addr) : PropertyKey × Property :=
  ("constructor", .data (.obj addr) true false true)

def nativeFunctionProperties (name : String) (length : Nat) : List (PropertyKey × Property) :=
  [("length", .data (.num (Float.ofNat length)) false false true),
   ("name", .data (.str name) false false true)]

def integerViewBaseObject : Obj :=
  { proto := some objectProto,
    props := [constructorLink integerViewBaseConstructor] ++
      ["buffer", "byteLength", "byteOffset", "length"].map (hostAccessor "TypedArray.prototype") ++
      hostMembers "TypedArray.prototype"
        ["at", "copyWithin", "entries", "every", "fill", "filter", "find", "findIndex",
         "findLast", "findLastIndex", "forEach", "includes", "indexOf", "join", "keys",
         "lastIndexOf", "map", "reduce", "reduceRight", "reverse", "set", "slice", "some",
         "sort", "subarray", "toLocaleString", "toReversed", "toSorted", "values", "with"] ++
      [((PropertyKey.str "toString"), .data (.host "Array.prototype.toString") true false true),
       hostIterator "TypedArray.prototype.values",
       (.wellKnownSymbol .toStringTag, .accessor (.host "get TypedArray.prototype.[Symbol.toStringTag]") .undef false true)] }

/-- Materialize the reserved slots in the same order used by `realmSlotAddr`. -/
def realmSlotObject : RealmSlot → Obj
  | .objectConstructorLink => { proto := some functionProto, code := some (.host IntrinsicName.object), props := [] }
  | .mapIteratorPrototype =>
    { proto := some iteratorProto,
      props := [intrinsicLink "next" ⟨IntrinsicName.mapIteratorPrototypeNext⟩, stringTag "Map Iterator"] }
  | .errorPrototype => errorPrototypeFor objectProto (.host Error.identity)
  | .errorConstructor => errorConstructorFor functionProto errorProto
  | .globalObject => { proto := none, props := [] }
  | .promisePrototype => Promise.prototype objectProto
  | .collectionPrototype k => collectionPrototype k
  | .chromiumErrorPrototype => errorPrototypeFor objectProto (.obj chromiumErrorConstructor)
  | .chromiumErrorConstructor => chromiumErrorConstructorObjectFor functionProto chromiumErrorProto
  | .nativeErrorPrototype kind =>
    nativeErrorPrototypeFor chromiumErrorProto (nativeErrorConstructor kind) kind
  | .nativeErrorConstructor kind =>
    nativeErrorConstructorFor chromiumErrorConstructor (nativeErrorProto kind) kind
  | .domExceptionPrototype => domExceptionPrototypeFor chromiumErrorProto domExceptionConstructor
  | .domExceptionConstructor => domExceptionConstructorObjectFor functionProto domExceptionProto
  | .integerViewBase => integerViewBaseObject
  | .integerViewBaseConstructor =>
    { proto := some functionProto, code := some (.host "%TypedArray%"),
      props := nativeFunctionProperties "TypedArray" 0 ++
        [fixedProperty "prototype" (.obj integerViewBase)] ++
        hostMembers "TypedArray" ["from", "of"] }
  | .integerViewPrototype kind =>
    { proto := some integerViewBase,
      props := [constructorLink (integerViewConstructor kind),
        fixedProperty "BYTES_PER_ELEMENT" (.num (Float.ofNat kind.width))] }
  | .integerViewConstructor kind =>
    { proto := some integerViewBaseConstructor, code := some (.host kind.name),
      props := nativeFunctionProperties kind.name 3 ++
        [fixedProperty "prototype" (.obj (integerViewProto kind)),
         fixedProperty "BYTES_PER_ELEMENT" (.num (Float.ofNat kind.width))] }

/-- The intrinsic prototypes, with every member a value of the host. `Function.prototype` is itself callable. -/
def builtins : Array Obj :=
  #[{ proto := none,
      props :=
        [intrinsicLink "constructor" .object] ++ hostMembers "Object.prototype" objectProtoMethods ++
          [hostAccessor "Object.prototype" "__proto__"] },
      { proto := some objectProto, code := some (.host "Function.prototype"),
        props :=
          [(PropertyKey.str "length", Property.data (.num 0) false false true),
              ("name", .data (.str "") false false true),
              (.wellKnownSymbol .hasInstance,
                .data (.host "Function.prototype[Symbol.hasInstance]") false false false),
              hostAccessor "Function.prototype" "arguments",
              hostAccessor "Function.prototype" "caller"] ++
            hostMembers "Function.prototype" ["apply", "bind", "call"] ++
            [intrinsicLink "constructor" .function] ++ hostMembers "Function.prototype" ["toString"] },
      { proto := some objectProto, array := true,
        props :=
          ("length", .data (.num 0) true false false) ::
            ([intrinsicLink "constructor" .array] ++ hostMembers "Array.prototype" arrayProtoMethods ++
              [hostIterator "Array.prototype.values"]) },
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
