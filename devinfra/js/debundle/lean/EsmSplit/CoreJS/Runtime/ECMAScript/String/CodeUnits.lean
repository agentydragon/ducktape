module

public import EsmSplit.CoreJS.Runtime.Coercion

@[expose] public section

namespace CoreJS

/-- Slice the original code units, including boundaries inside surrogate pairs. -/
def stringSlice (text : JSString) (args : List Primitive) : Except Abort JSString := do
  let units := text.units
  let length := units.length
  let first ← relativeSliceIndex length (args.headD .undef)
  let last ← match args[1]?.getD .undef with
    | .undef => pure length
    | arg => relativeSliceIndex length arg
  return JSString.ofUnits ((units.drop first).take (last - first))

/-- Clamp endpoints to the string and swap reversed bounds, preserving individual UTF-16 code units. -/
def stringSubstring (text : JSString) (args : List Primitive) : Except Abort JSString := do
  let units := text.units
  let length := units.length
  let bound (arg : Primitive) : Except Abort Nat := do
    let n ← toNumber arg.val
    return if n.isInf then (if n < 0 then 0 else length) else min length (Num.truncInt n).toNat
  let first ← bound (args.headD .undef)
  let last ← match args[1]?.getD .undef with
    | .undef => pure length
    | arg => bound arg
  return JSString.ofUnits ((units.drop (min first last)).take (max first last - min first last))

/-- String.fromCharCode converts each argument to Uint16, retaining unpaired surrogates. -/
def stringFromCharCode (args : List Primitive) : Except Abort JSString := do
  let units ← args.mapM fun p => do
    let n ← toNumber p.val
    return (Num.toUint32 n).toUInt16
  return JSString.ofUnits units

end CoreJS

end
