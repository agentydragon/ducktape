module

public import EsmSplit.CoreJS.Runtime.ECMAScript.SpecRealm.Heap
public import EsmSplit.CoreJS.Runtime.Object.Properties

@[expose] public section

namespace CoreJS

variable {W : World}

def SpecRealm.stringIteratorPrototype : Addr :=
  ⟨0, (SpecRealm.addr "%StringIteratorPrototype%").index⟩

/-- [String.prototype [ @@iterator ]](https://tc39.es/ecma262/#sec-string.prototype-%symbol.iterator%)
yields one substring per [CodePointAt](https://tc39.es/ecma262/#sec-codepointat),
including lone surrogates. Only for primitive strings consumed to exhaustion
without callbacks or an abrupt exit that would require IteratorClose. -/
def readStringIterator (text : JSString) : M W (List JSString) := do
  let why := "iterator method differs from the modeled intrinsic"
  checkOwnDataMethod SpecRealm.stringPrototype (.symbol (.wellKnown .iterator))
    (SpecRealm.addr "%String.prototype[%Symbol.iterator%]%") why
  checkOwnDataMethod SpecRealm.stringIteratorPrototype (.str "next")
    (SpecRealm.addr "%StringIteratorPrototype.next%") why
  return (JSString.pieces text.units).map fun
    | .inl c => .text (String.singleton c)
    | .inr unit => .ofUnits [unit]

end CoreJS

end
