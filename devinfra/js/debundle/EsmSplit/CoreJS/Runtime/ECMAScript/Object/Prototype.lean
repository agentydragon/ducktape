module

public import EsmSplit.CoreJS.RealmLayout

@[expose] public section

/-! The initial ordinary object prototype and its own properties. -/

namespace CoreJS

@[match_pattern] abbrev Object.createHandle : String := IntrinsicName.objectCreate
@[match_pattern] abbrev Object.definePropertiesHandle : String := "%Object.defineProperties%"
@[match_pattern] abbrev Object.freezeHandle : String := "%Object.freeze%"
@[match_pattern] abbrev Object.getOwnPropertyDescriptorsHandle : String := "%Object.getOwnPropertyDescriptors%"
@[match_pattern] abbrev Object.getOwnPropertyNamesHandle : String := "%Object.getOwnPropertyNames%"
@[match_pattern] abbrev Object.getOwnPropertySymbolsHandle : String := "%Object.getOwnPropertySymbols%"
@[match_pattern] abbrev Object.setPrototypeOfHandle : String := IntrinsicName.objectSetPrototypeOf
@[match_pattern] abbrev Object.prototypeHandle : String := "%Object.prototype%"
@[match_pattern] abbrev Object.assignHandle : String := "%Object.assign%"
@[match_pattern] abbrev Object.definePropertyHandle : String := IntrinsicName.objectDefineProperty
@[match_pattern] abbrev Object.hasOwnHandle : String := "%Object.hasOwn%"
@[match_pattern] abbrev Object.isHandle : String := "%Object.is%"
@[match_pattern] abbrev Object.isExtensibleHandle : String := "%Object.isExtensible%"
@[match_pattern] abbrev Object.isFrozenHandle : String := "%Object.isFrozen%"
@[match_pattern] abbrev Object.isSealedHandle : String := "%Object.isSealed%"
@[match_pattern] abbrev Object.preventExtensionsHandle : String := "%Object.preventExtensions%"
@[match_pattern] abbrev Object.sealHandle : String := "%Object.seal%"

def Object.prototypeToStringHandle : String :=
  IntrinsicName.prototypeMethod "Object.prototype" "toString"

def Object.prototypeHasOwnPropertyHandle : String :=
  IntrinsicName.prototypeMethod "Object.prototype" "hasOwnProperty"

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
