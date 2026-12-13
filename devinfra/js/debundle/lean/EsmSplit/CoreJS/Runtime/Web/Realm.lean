module

public import EsmSplit.CoreJS.RealmLayout
public import EsmSplit.CoreJS.Runtime.Web.DOMException
public import EsmSplit.CoreJS.Runtime.Web.Error

@[expose] public section

/-! Objects and observed constructor identities in the Chromium Error snapshot. -/

namespace CoreJS

def chromiumRealmSlotObject : ChromiumRealmSlot → Obj
  | .errorPrototype => errorPrototypeFor objectProto (.obj chromiumErrorConstructor)
  | .errorConstructor => chromiumErrorConstructorObjectFor functionProto chromiumErrorProto
  | .nativeErrorPrototype kind =>
    nativeErrorPrototypeFor chromiumErrorProto (nativeErrorConstructor kind) kind
  | .nativeErrorConstructor kind =>
    nativeErrorConstructorFor chromiumErrorConstructor (nativeErrorProto kind) kind
  | .domExceptionPrototype => domExceptionPrototypeFor chromiumErrorProto (.obj domExceptionConstructor)
  | .domExceptionConstructor => domExceptionConstructorObjectFor functionProto domExceptionProto

/-- Addresses of the Chromium realm's Error constructors, keyed by observed identity. -/
def errorRealmConstructor? : String → Option {a : Addr // a.region = 0}
  | Error.identity => some ⟨chromiumErrorConstructor, rfl⟩
  | DOMException.identity => some ⟨domExceptionConstructor, rfl⟩
  | name => (NativeErrorKind.all.find? (·.identity == name)).map fun k => ⟨nativeErrorConstructor k, rfl⟩

def errorRealmAddr? : Val → Option Addr
  | .host name => (errorRealmConstructor? name).map Subtype.val
  | _ => none

theorem errorRealmAddr?_region {v a} (found : errorRealmAddr? v = some a) : a.region = 0 := by
  cases v <;> try cases found
  case host name =>
    obtain ⟨entry, _, rfl⟩ := Option.map_eq_some_iff.mp found
    exact entry.property

end CoreJS

end
