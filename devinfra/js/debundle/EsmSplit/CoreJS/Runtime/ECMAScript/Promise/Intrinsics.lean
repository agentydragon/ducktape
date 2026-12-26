module

public import EsmSplit.CoreJS.ObjectModel

@[expose] public section

/-! The Promise identity and prototype used by the modeled ECMAScript realm. -/

namespace CoreJS

@[match_pattern] abbrev Promise.identity : String := "%Promise%"
@[match_pattern] abbrev Promise.resolve : String := "%Promise.resolve%"
@[match_pattern] abbrev Promise.reject : String := "%Promise.reject%"
@[match_pattern] abbrev Promise.prototypeThen : String := "%Promise.prototype.then%"
@[match_pattern] abbrev Promise.prototypeCatch : String := "%Promise.prototype.catch%"
@[match_pattern] abbrev Promise.prototypeFinally : String := "%Promise.prototype.finally%"

/-- Internal request used by the job runner to allocate a fresh resolver pair
in the same native registry as Promise construction. Not a global binding. -/
@[match_pattern] abbrev Promise.runThenable : String := "%NewPromiseResolveThenableJob%"

/-- The intrinsic prototype exists even without a global Promise binding.
Its constructor and methods can use the synchronous setup protocol. -/
def Promise.prototype (objectPrototype : Addr) : Obj :=
  { proto := some objectPrototype,
    props :=
      (PropertyKey.str "constructor", Property.data (.host Promise.identity) true false true) ::
        [intrinsicLink "then" ⟨Promise.prototypeThen⟩,
         intrinsicLink "catch" ⟨Promise.prototypeCatch⟩,
         intrinsicLink "finally" ⟨Promise.prototypeFinally⟩,
         stringTag "Promise"] }

/-- Modeled Promises start pending and inherit from the realm's Promise prototype. -/
def Promise.pendingObject (prototype : Addr) : Obj :=
  { proto := some prototype, props := [], kind := .promise (.pending []) }

end CoreJS

end
