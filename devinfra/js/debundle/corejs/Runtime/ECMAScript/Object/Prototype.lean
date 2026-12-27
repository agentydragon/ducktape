module

public import CoreJS.Runtime.ECMAScript.SpecRealm.Heap

@[expose] public section

/-! The initial ordinary object prototype and its own properties. -/

namespace CoreJS

@[match_pattern] abbrev Object.createHandle : HostIdentity := IntrinsicName.objectCreate
@[match_pattern] abbrev Object.definePropertiesHandle : HostIdentity := .intrinsic ⟨"%Object.defineProperties%"⟩
@[match_pattern] abbrev Object.freezeHandle : HostIdentity := .intrinsic ⟨"%Object.freeze%"⟩
@[match_pattern] abbrev Object.getOwnPropertyDescriptorsHandle : HostIdentity := .intrinsic ⟨"%Object.getOwnPropertyDescriptors%"⟩
@[match_pattern] abbrev Object.getOwnPropertyNamesHandle : HostIdentity := .intrinsic ⟨"%Object.getOwnPropertyNames%"⟩
@[match_pattern] abbrev Object.getOwnPropertySymbolsHandle : HostIdentity := .intrinsic ⟨"%Object.getOwnPropertySymbols%"⟩
@[match_pattern] abbrev Object.setPrototypeOfHandle : HostIdentity := IntrinsicName.objectSetPrototypeOf
@[match_pattern] abbrev Object.prototypeHandle : HostIdentity := .intrinsic ⟨"%Object.prototype%"⟩
@[match_pattern] abbrev Object.assignHandle : HostIdentity := .intrinsic ⟨"%Object.assign%"⟩
@[match_pattern] abbrev Object.definePropertyHandle : HostIdentity := IntrinsicName.objectDefineProperty
@[match_pattern] abbrev Object.hasOwnHandle : HostIdentity := .intrinsic ⟨"%Object.hasOwn%"⟩
@[match_pattern] abbrev Object.isHandle : HostIdentity := .intrinsic ⟨"%Object.is%"⟩
@[match_pattern] abbrev Object.isExtensibleHandle : HostIdentity := .intrinsic ⟨"%Object.isExtensible%"⟩
@[match_pattern] abbrev Object.isFrozenHandle : HostIdentity := .intrinsic ⟨"%Object.isFrozen%"⟩
@[match_pattern] abbrev Object.isSealedHandle : HostIdentity := .intrinsic ⟨"%Object.isSealed%"⟩
@[match_pattern] abbrev Object.preventExtensionsHandle : HostIdentity := .intrinsic ⟨"%Object.preventExtensions%"⟩
@[match_pattern] abbrev Object.sealHandle : HostIdentity := .intrinsic ⟨"%Object.seal%"⟩

def Object.prototypeToStringHandle : HostIdentity := .intrinsic ⟨"%Object.prototype.toString%"⟩

def Object.prototypeHasOwnPropertyHandle : HostIdentity := IntrinsicName.objectHasOwnProperty

def objectPrototype : Obj :=
  { proto := none, props := SpecRealm.properties (toString Object.prototypeHandle) }

end CoreJS

end
