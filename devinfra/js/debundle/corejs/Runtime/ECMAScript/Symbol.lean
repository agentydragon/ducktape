module

public import CoreJS.Runtime.ECMAScript.Error.Calls
public import CoreJS.Runtime.Coercion

@[expose] public section

/-! Built-in Symbol construction and the global symbol registry. -/

namespace CoreJS

def Symbol.prototypeHandle := (IntrinsicIdentity.ofPath "Symbol.prototype").handle
def Symbol.toStringHandle := (IntrinsicIdentity.member "Symbol.prototype" "toString").handle
def Symbol.valueOfHandle := (IntrinsicIdentity.member "Symbol.prototype" "valueOf").handle

variable {W : World}

/-- Allocate an identity for an unregistered symbol in the current unit's region. -/
def allocSymbol : M W Val :=
  (fun a => .symbol (.fresh a)) <$> alloc { proto := none, props := [] }

/-- `Symbol(description)` converts a supplied description before allocating. The evaluator records the identity;
reading the description is outside its fragment. -/
def symbolCreate : Val → M W Val
  | .undef => allocSymbol
  | description => lift (toStr description) >>= fun _ => allocSymbol

/-- `Symbol.for(key)` (ECMA-262 § Symbol.for): ToString of `key`, then the registry's symbol for that string. A key
that needs user code to convert (an object) ends the run, as every such conversion does (`needsPrimitive`). -/
def symbolFor (key : Val) : M W Val := do
  let key ← lift (toStr key)
  pure (.symbol (.registered key))

/-- `Symbol.keyFor(sym)` (ECMA-262 § Symbol.keyFor): the key of a registered symbol; `undefined` for any other symbol,
the well-known ones included. -/
def symbolKeyFor : Val → M W Val
  | .symbol (.registered key) => pure (.str key)
  | .symbol (.wellKnown _) | .symbol (.fresh _) => pure .undef
  | .checkerSymbol _ _ => unknown "Symbol.keyFor inspects a checker symbol"
  | .host name => unknown s!"host value {name} is inspected"
  | .undef | .null | .bool _ | .num _ | .bigint _ | .str _ | .obj _ | .error .. =>
    Error.raiseType "Symbol.keyFor needs a symbol"

end CoreJS

end
