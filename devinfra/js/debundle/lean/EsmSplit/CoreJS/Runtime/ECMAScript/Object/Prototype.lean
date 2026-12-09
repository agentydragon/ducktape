module

public import EsmSplit.CoreJS.RealmLayout

@[expose] public section

/-! The initial ordinary object prototype and its own properties. -/

namespace CoreJS

/-- The string-keyed members of `Object.prototype`. A program reads one from any object that has no property of that name. -/
def objectProtoMethods : List String :=
  ["__defineGetter__", "__defineSetter__", "hasOwnProperty", "__lookupGetter__",
    "__lookupSetter__", "isPrototypeOf", "propertyIsEnumerable", "toString", "valueOf",
    "toLocaleString"]

def objectPrototype : Obj :=
  { proto := none,
    props :=
      [intrinsicLink "constructor" .object] ++ hostMembers "Object.prototype" objectProtoMethods ++
        [hostAccessor "Object.prototype" "__proto__"] }

end CoreJS

end
