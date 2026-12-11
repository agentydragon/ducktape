module

public import EsmSplit.CoreJS.RealmLayout

@[expose] public section

/-! The initial Array and Array Iterator prototypes. -/

namespace CoreJS

@[match_pattern] abbrev Array.isArrayHandle : String := "%Array.isArray%"
@[match_pattern] abbrev Array.prototypeHandle : String := "%Array.prototype%"

def Array.prototypeAtHandle : String := (IntrinsicIdentity.member "Array.prototype" "at").handle

def arrayProtoMethods : List String :=
  ["at", "concat", "copyWithin", "fill", "find", "findIndex", "findLast",
    "findLastIndex", "lastIndexOf", "pop", "push", "reverse", "shift", "unshift", "slice", "sort",
    "splice", "includes", "indexOf", "join", "keys", "entries", "values", "forEach", "filter",
    "flat", "flatMap", "map", "every", "some", "reduce", "reduceRight", "toReversed", "toSorted",
    "toSpliced", "with", "toLocaleString", "toString"]

def arrayPrototype : Obj :=
  { proto := some objectProto, array := true,
    props :=
      ("length", .data (.num 0) true false false) ::
        ([intrinsicLink "constructor" .array] ++ hostMembers "Array.prototype" arrayProtoMethods ++
          [hostIterator "Array.prototype.values"]) }

def arrayIteratorPrototype : Obj :=
  { proto := some iteratorProto,
    props := hostMembers "ArrayIterator.prototype" ["next"] ++ [stringTag "Array Iterator"] }

end CoreJS

end
