module

public import EsmSplit.CoreJS.RealmLayout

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
  (IntrinsicIdentity.ofPath k.global).handle

/-- Decode the constructor handle returned by a host observation. -/
def ofHostHandle? (handle : String) : Option CollectionKind :=
  all.find? (·.identity == handle)

theorem ofHostHandle?_identity (k : CollectionKind) : ofHostHandle? k.identity = some k := by
  cases k <;> decide

end CollectionKind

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
        [size] ++ [intrinsicLink "values" ⟨Collection.mapPrototypeValuesHandle⟩, hostIterator "Map.prototype.entries"]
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

def mapIteratorPrototype : Obj :=
  { proto := some iteratorProto,
    props := [intrinsicLink "next" ⟨Collection.mapIteratorPrototypeNextHandle⟩, stringTag "Map Iterator"] }

end CoreJS

end
