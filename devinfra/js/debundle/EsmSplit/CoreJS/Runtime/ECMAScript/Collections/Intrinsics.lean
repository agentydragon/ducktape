module

public import EsmSplit.CoreJS.Runtime.ECMAScript.SpecRealm.Heap

@[expose] public section

/-! The initial Map, Set, weak collection, and Map Iterator prototypes. -/

namespace CoreJS

@[match_pattern] abbrev Collection.mapIteratorPrototypeNextHandle : String := "%MapIteratorPrototype.next%"
@[match_pattern] abbrev Collection.mapPrototypeValuesHandle : String := "%Map.prototype.values%"

namespace CollectionKind

/-- The standard global binding that holds the constructor. -/
def global : CollectionKind → String
  | .map => "Map"
  | .set => "Set"
  | .weakMap => "WeakMap"
  | .weakSet => "WeakSet"

/-- The host identity of the intrinsic constructor, such as `%WeakMap%`. -/
def identity (k : CollectionKind) : String :=
  IntrinsicName.ofPath k.global

/-- Decode the constructor handle returned by a host observation. -/
def ofHostHandle? (handle : String) : Option CollectionKind :=
  all.find? (·.identity == handle)

theorem ofHostHandle?_identity (k : CollectionKind) : ofHostHandle? k.identity = some k := by
  cases k <;> decide

end CollectionKind

/-- An intrinsic collection prototype (ECMA-262 § 24.1.3, 24.2.4, 24.3.3, 24.4.3). -/
def collectionPrototype (k : CollectionKind) : Obj :=
  { proto := some objectProto, props := SpecRealm.properties (IntrinsicName.ofPath s!"{k.global}.prototype") }

def mapIteratorPrototype : Obj :=
  { proto := some iteratorProto,
    props := SpecRealm.properties "%MapIteratorPrototype%" }

end CoreJS

end
