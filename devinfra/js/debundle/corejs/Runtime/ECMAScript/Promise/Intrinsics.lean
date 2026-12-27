module

public import CoreJS.Runtime.ECMAScript.SpecRealm.Heap

@[expose] public section

/-! The Promise identity and prototype used by the modeled ECMAScript realm. -/

namespace CoreJS

@[match_pattern] abbrev Promise.identity : HostIdentity := .intrinsic ⟨"%Promise%"⟩
@[match_pattern] abbrev Promise.resolve : HostIdentity := .intrinsic ⟨"%Promise.resolve%"⟩
@[match_pattern] abbrev Promise.reject : HostIdentity := .intrinsic ⟨"%Promise.reject%"⟩
@[match_pattern] abbrev Promise.prototypeThen : HostIdentity := .intrinsic ⟨"%Promise.prototype.then%"⟩
@[match_pattern] abbrev Promise.prototypeCatch : HostIdentity := .intrinsic ⟨"%Promise.prototype.catch%"⟩
@[match_pattern] abbrev Promise.prototypeFinally : HostIdentity := .intrinsic ⟨"%Promise.prototype.finally%"⟩

/-- Internal request used by the job runner to allocate a fresh resolver pair
in the same native registry as Promise construction. Not a global binding. -/
@[match_pattern] abbrev Promise.runThenable : HostIdentity := .intrinsic ⟨"%NewPromiseResolveThenableJob%"⟩

/-- The intrinsic prototype exists even without a global Promise binding.
Its constructor and methods can use the synchronous setup protocol. -/
def Promise.prototype (objectPrototype : Addr) : Obj :=
  { proto := some objectPrototype,
    props := SpecRealm.properties "%Promise.prototype%" }

/-- Modeled Promises start pending and inherit from the realm's Promise prototype. -/
def Promise.pendingObject (prototype : Addr) : Obj :=
  { proto := some prototype, props := [], kind := .promise (.pending []) }

end CoreJS

end
