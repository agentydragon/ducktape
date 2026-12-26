module

public import EsmSplit.CoreJS.Runtime.ECMAScript.SpecRealm.Heap

@[expose] public section

/-! The initial Array and Array Iterator prototypes. -/

namespace CoreJS

@[match_pattern] abbrev Array.isArrayHandle : String := "%Array.isArray%"
@[match_pattern] abbrev Array.prototypeHandle : String := "%Array.prototype%"

def Array.prototypeAtHandle : String := "%Array.prototype.at%"

def arrayPrototype : Obj :=
  { proto := some objectProto, kind := .array,
    props := ("length", .data (.num 0) true false false) :: SpecRealm.properties Array.prototypeHandle }

/-- The spec-owned Array Iterator next function, reached through the
spec-materialized `%ArrayIteratorPrototype%` object. -/
def arrayIteratorNextAddr : Addr := SpecRealm.addr "%ArrayIteratorPrototype.next%"

@[match_pattern] abbrev arrayIteratorNextValue : Val := .obj arrayIteratorNextAddr

def arrayIteratorPrototype : Obj := SpecRealm.materialize "%ArrayIteratorPrototype%"

end CoreJS

end
