module

public import EsmSplit.CoreJS.RealmLayout
public import EsmSplit.CoreJS.Runtime.ECMAScript.SpecRealm.Heap

@[expose] public section

/-! The initial Array and Array Iterator prototypes. -/

namespace CoreJS

@[match_pattern] abbrev Array.isArrayHandle : String := "%Array.isArray%"
@[match_pattern] abbrev Array.prototypeHandle : String := "%Array.prototype%"

def Array.prototypeAtHandle : String := IntrinsicName.prototypeMethod "Array.prototype" "at"

def arrayProtoMethods : List String :=
  ["at", "concat", "copyWithin", "fill", "find", "findIndex", "findLast",
    "findLastIndex", "lastIndexOf", "pop", "push", "reverse", "shift", "unshift", "slice", "sort",
    "splice", "includes", "indexOf", "join", "keys", "entries", "values", "forEach", "filter",
    "flat", "flatMap", "map", "every", "some", "reduce", "reduceRight", "toReversed", "toSorted",
    "toSpliced", "with", "toLocaleString", "toString"]

def arrayPrototype : Obj :=
  { proto := some objectProto, kind := .array,
    props :=
      ("length", .data (.num 0) true false false) ::
        ([intrinsicLink "constructor" .array] ++ hostMembers "Array.prototype" arrayProtoMethods ++
          [hostIterator "Array.prototype.values"]) }

/-- The spec-owned Array Iterator next function, reached through the
spec-materialized `%ArrayIteratorPrototype%` object. -/
def arrayIteratorNextAddr : Addr := SpecRealm.addr "%ArrayIteratorPrototype.next%"

@[match_pattern] abbrev arrayIteratorNextValue : Val := .obj arrayIteratorNextAddr

def arrayIteratorPrototype : Obj := SpecRealm.materialize "%ArrayIteratorPrototype%"

end CoreJS

end
