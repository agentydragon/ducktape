module

public import CoreJS.Runtime.ECMAScript.SpecRealm.Heap

@[expose] public section

/-! The initial typed-array constructor and prototype chains. -/

namespace CoreJS

/-- Global lookup and the heap constructor use the same intrinsic identity.
The binding name alone does not authorize native dispatch. -/
def IntegerViewKind.identity (kind : IntegerViewKind) : IntrinsicIdentity :=
  IntrinsicIdentity.ofPath kind.name

def IntegerViewKind.ofHostHandle? (handle : HostIdentity) : Option IntegerViewKind :=
  all.find? (HostIdentity.intrinsic ·.identity == handle)

def integerViewBaseObject : Obj :=
  { proto := some objectProto, props := SpecRealm.properties "%TypedArray.prototype%" }

def integerViewBaseConstructorObject : Obj :=
  { proto := some functionProto, code := some (.host (.intrinsic .«%TypedArray%»)),
    props := nativeFunctionProperties "TypedArray" 0 ++ SpecRealm.properties "%TypedArray%" }

/-- [TypedArray constructors](https://tc39.es/ecma262/#sec-typedarray-constructors)
and [their prototypes](https://tc39.es/ecma262/#sec-properties-of-the-typedarray-prototype-objects)
for the integer views supported by this runtime. CreateIntrinsics populates
reserved slots before user code runs. The generated rows keep property
order and resolve both links through the same addresses as global lookup.
Later mutations affect the heap, never these initialization records. -/
def integerViewPrototypeObject (kind : IntegerViewKind) : Obj :=
  SpecRealm.materialize (IntrinsicIdentity.pathHandle s!"{kind.name}.prototype")

def integerViewConstructorObject (kind : IntegerViewKind) : Obj :=
  SpecRealm.materialize (IntrinsicIdentity.pathHandle kind.name)

end CoreJS

end
