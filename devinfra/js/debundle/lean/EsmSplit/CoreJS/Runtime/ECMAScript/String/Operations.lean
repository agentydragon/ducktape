module

public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Construction
public import EsmSplit.CoreJS.Runtime.Object.Access

@[expose] public section

/-! String operations that may read a property or call JavaScript. -/

namespace CoreJS

variable {W : World}

def stringSplitLimit : Val → M W Nat
  | .undef => pure (2 ^ 32 - 1)
  | .num value => pure (Num.toUint32 value)
  | _ => unknown "String.prototype.split limit requires a Number or undefined"

/-- The host selects this primitive for the intrinsic method, with no own
String.prototype[Symbol.split]. The inherited lookup can still reach a getter
or a hook installed on the modeled Object.prototype. Read and call the hook
before inspecting the limit; the hook receives its original value. -/
def stringSplit (call : Call W) (receiver separator limit : Val) : M W Val := do
  match receiver, separator with
  | .str text, .str delim =>
    let method ← getProp call separator (.wellKnownSymbol .split)
    if method = .undef ∨ method = .null then
      let max ← stringSplitLimit limit
      let parts := ((text.split delim).take max).map Val.str
      .obj <$> alloc (sparseArrayObject [] parts)
    else
      call method separator [receiver, limit]
  | _, _ => unknown "String.prototype.split requires primitive string receiver and separator"

end CoreJS

end
