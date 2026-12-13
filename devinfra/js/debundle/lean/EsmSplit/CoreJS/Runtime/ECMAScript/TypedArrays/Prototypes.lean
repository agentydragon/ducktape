module

public import EsmSplit.CoreJS.RealmLayout

@[expose] public section

/-! The initial typed-array constructor and prototype chains. -/

namespace CoreJS

/-- Global lookup and the heap constructor use the same intrinsic identity.
The binding name alone does not authorize native dispatch. -/
def IntegerViewKind.identity (kind : IntegerViewKind) : IntrinsicIdentity :=
  IntrinsicIdentity.ofPath kind.name

def IntegerViewKind.ofHostHandle? (handle : String) : Option IntegerViewKind :=
  all.find? (·.identity.handle == handle)

/-- The initial writable, non-enumerable, configurable global data properties
point to the same realm constructors as the prototype links. The record is
private to identifier resolution, so unrelated global properties are not modeled. -/
def integerViewGlobalObject : Obj :=
  { proto := none, props := IntegerViewKind.all.map fun kind =>
      (.str kind.name, .data (.obj (integerViewConstructor kind)) true false true) }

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
       (.symbol (.wellKnown .toStringTag), .accessor (.host "get TypedArray.prototype.[Symbol.toStringTag]") .undef false true)] }

def integerViewBaseConstructorObject : Obj :=
  { proto := some functionProto, code := some (.host "%TypedArray%"),
    props := nativeFunctionProperties "TypedArray" 0 ++
      [fixedProperty "prototype" (.obj integerViewBase)] ++
      hostMembers "TypedArray" ["from", "of"] }

def integerViewPrototypeObject (kind : IntegerViewKind) : Obj :=
  { proto := some integerViewBase,
    props := [constructorLink (integerViewConstructor kind),
      fixedProperty "BYTES_PER_ELEMENT" (.num (Float.ofNat kind.width))] }

def integerViewConstructorObject (kind : IntegerViewKind) : Obj :=
  { proto := some integerViewBaseConstructor, code := some (.host kind.identity.handle),
    props := nativeFunctionProperties kind.name 3 ++
      [fixedProperty "prototype" (.obj (integerViewProto kind)),
       fixedProperty "BYTES_PER_ELEMENT" (.num (Float.ofNat kind.width))] }

end CoreJS

end
