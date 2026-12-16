module

public import EsmSplit.CoreJS.Runtime.ECMAScript.SpecRealm.Heap
public import EsmSplit.CoreJS.Runtime.Object.Properties

@[expose] public section

namespace CoreJS

variable {W : World}

def SpecRealm.stringIteratorPrototype : Addr :=
  ⟨0, (SpecRealm.addr "%StringIteratorPrototype%").index⟩

/-- [GetIterator](https://tc39.es/ecma262/#sec-getiterator) and
[GetIteratorFromMethod](https://tc39.es/ecma262/#sec-getiteratorfrommethod)
may run user code. A snapshot requires the original method in a live own
data property, including for the cached `next` method. -/
def checkIteratorMethod (proto : Addr) (key : PropertyKey) (expected : Addr) : M W Unit := do
  let obj ← getNonProxyObj proto
  if let some (.data (.obj method) ..) := obj.props.lookup key then
    if method == expected then return ()
  unknown "iterator method differs from the modeled intrinsic"

/-- [String.prototype [ @@iterator ]](https://tc39.es/ecma262/#sec-string.prototype-%symbol.iterator%)
yields one substring per [CodePointAt](https://tc39.es/ecma262/#sec-codepointat),
including lone surrogates. Only for primitive strings consumed to exhaustion
without callbacks or an abrupt exit that would require IteratorClose. -/
def readStringIterator (text : JSString) : M W (List JSString) := do
  checkIteratorMethod SpecRealm.stringPrototype (.symbol (.wellKnown .iterator))
    (SpecRealm.addr "%String.prototype[%Symbol.iterator%]%")
  checkIteratorMethod SpecRealm.stringIteratorPrototype (.str "next")
    (SpecRealm.addr "%StringIteratorPrototype.next%")
  return (JSString.pieces text.units).map fun
    | .inl c => .text (String.singleton c)
    | .inr unit => .ofUnits [unit]

end CoreJS

end
