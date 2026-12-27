module

public import CoreJS.Runtime.ECMAScript.SpecRealm.Heap
public import CoreJS.Runtime.Property.Basic

@[expose] public section

namespace CoreJS

variable {W : World}

def SpecRealm.stringIteratorPrototype : Addr :=
  ⟨0, (SpecRealm.addrFixed IntrinsicId.«%StringIteratorPrototype%»).index⟩

/-- [String.prototype [ @@iterator ]](https://tc39.es/ecma262/#sec-string.prototype-%symbol.iterator%)
yields one substring per [CodePointAt](https://tc39.es/ecma262/#sec-codepointat),
including lone surrogates. The string is immutable and next is cached. Callers
that stop early must separately check the live return method. -/
def readStringIterator (text : JSString) : M W (List JSString) := do
  let why := "iterator method differs from the modeled intrinsic"
  checkOwnDataMethod SpecRealm.stringPrototype (.symbol (.wellKnown .iterator))
    (SpecRealm.addrFixed IntrinsicId.«%String.prototype[%Symbol.iterator%]%») why
  checkOwnDataMethod SpecRealm.stringIteratorPrototype (.str "next")
    (SpecRealm.addrFixed IntrinsicId.«%StringIteratorPrototype.next%») why
  return (JSString.pieces text.units).map fun
    | .inl c => .text (String.singleton c)
    | .inr unit => .ofUnits [unit]

end CoreJS

end
