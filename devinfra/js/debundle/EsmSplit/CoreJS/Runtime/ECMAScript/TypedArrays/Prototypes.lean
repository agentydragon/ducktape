module

public import EsmSplit.CoreJS.Runtime.ECMAScript.SpecRealm.Heap

@[expose] public section

/-! The initial typed-array constructor and prototype chains. -/

namespace CoreJS

/-- Global lookup and the heap constructor use the same intrinsic identity.
The binding name alone does not authorize native dispatch. -/
def IntegerViewKind.identity (kind : IntegerViewKind) : IntrinsicIdentity :=
  IntrinsicIdentity.ofPath kind.name

def IntegerViewKind.ofHostHandle? (handle : String) : Option IntegerViewKind :=
  all.find? (·.identity.handle == handle)

def integerViewBaseObject : Obj :=
  { proto := some objectProto,
    props := [constructorLink integerViewBaseConstructor] ++
      ["buffer", "byteLength", "byteOffset", "length"].map (fun key =>
        (PropertyKey.str key, Property.accessor (.host s!"get %TypedArray.prototype.{key}%") .undef false true)) ++
      hostMembers "TypedArray.prototype"
        ["at", "copyWithin", "entries", "every", "fill", "filter", "find", "findIndex",
         "findLast", "findLastIndex", "forEach", "includes", "indexOf", "join", "keys",
         "lastIndexOf", "map", "reduce", "reduceRight", "reverse", "set", "slice", "some",
         "sort", "subarray", "toLocaleString", "toReversed", "toSorted", "values", "with"] ++
      [((PropertyKey.str "toString"), .data (.host "%Array.prototype.toString%") true false true),
       hostIterator "%TypedArray.prototype.values%",
       (.symbol (.wellKnown .toStringTag), .accessor (.host "get %TypedArray.prototype[%Symbol.toStringTag%]%") .undef false true)] }

def integerViewBaseConstructorObject : Obj :=
  { proto := some functionProto, code := some (.host "%TypedArray%"),
    props := nativeFunctionProperties "TypedArray" 0 ++
      [fixedProperty "prototype" (.obj integerViewBase)] ++
      hostMembers "TypedArray" ["from", "of"] }

/-- [TypedArray constructors](https://tc39.es/ecma262/#sec-typedarray-constructors)
and [their prototypes](https://tc39.es/ecma262/#sec-properties-of-the-typedarray-prototype-objects)
for the integer views supported by this runtime. CreateIntrinsics populates
reserved slots before user code runs. The generated rows keep property
order and resolve both links through the same addresses as global lookup.
Later mutations affect the heap, never these initialization records. -/
def integerViewPrototypeObject (kind : IntegerViewKind) : Obj :=
  SpecRealm.materialize (IntrinsicName.ofPath s!"{kind.name}.prototype")

def integerViewConstructorObject (kind : IntegerViewKind) : Obj :=
  SpecRealm.materialize kind.identity.handle

end CoreJS

end
