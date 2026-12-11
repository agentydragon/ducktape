module

public import EsmSplit.CoreJS.ObjectModel

@[expose] public section

/-! The Promise identity and prototype used by the modeled ECMAScript realm. -/

namespace CoreJS

@[match_pattern] abbrev Promise.identity : String := "%Promise%"
@[match_pattern] abbrev Promise.resolve : String := "%Promise.resolve%"
@[match_pattern] abbrev Promise.reject : String := "%Promise.reject%"
@[match_pattern] abbrev Promise.prototypeThen : String := "Promise.prototype.then"
@[match_pattern] abbrev Promise.prototypeCatch : String := "Promise.prototype.catch"
@[match_pattern] abbrev Promise.prototypeFinally : String := "Promise.prototype.finally"

/-- The intrinsic prototype exists even without a global Promise binding.
Its constructor and methods can use the synchronous setup protocol. -/
def Promise.prototype (objectPrototype : Addr) : Obj :=
  { proto := some objectPrototype,
    props :=
      (PropertyKey.str "constructor", Property.data (.host Promise.identity) true false true) ::
        [intrinsicLink "then" (.member "Promise.prototype" "then"),
         intrinsicLink "catch" (.member "Promise.prototype" "catch"),
         intrinsicLink "finally" (.member "Promise.prototype" "finally"),
         stringTag "Promise"] }

/-- Modeled Promises start pending and inherit from the realm's Promise prototype. -/
def Promise.pendingObject (prototype : Addr) : Obj :=
  { proto := some prototype, props := [], promise := some .pending }

end CoreJS

end
