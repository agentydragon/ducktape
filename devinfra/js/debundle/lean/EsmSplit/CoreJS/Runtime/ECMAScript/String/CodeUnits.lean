module

public import EsmSplit.CoreJS.Runtime.Coercion

@[expose] public section

namespace CoreJS

/-! String operations that work directly on the ECMAScript UTF-16 code units. -/

/-- Return the Unicode code point at the ToIntegerOrInfinity index, or none when it is out of bounds.
An unpaired surrogate is returned as its code unit. -/
def stringCodePointAt (text : JSString) (args : List Primitive) : Except Abort (Option Nat) := do
  let n ← toNumber (args.headD .undef).val
  if n.isInf then return none
  let index := Num.truncInt n
  if index < 0 || index ≥ Int.ofNat text.units.length then return none
  let i := index.toNat
  let some first := text.units[i]? | return none
  let firstCode := first.toNat
  if 0xd800 ≤ firstCode && firstCode ≤ 0xdbff then
    if let some second := text.units[i + 1]? then
      let secondCode := second.toNat
      if 0xdc00 ≤ secondCode && secondCode ≤ 0xdfff then
        return some (0x10000 + (firstCode - 0xd800) * 0x400 + secondCode - 0xdc00)
  return some firstCode

/-- Slice the original code units, including boundaries inside surrogate pairs. -/
def stringSlice (text : JSString) (args : List Primitive) : Except Abort JSString := do
  let units := text.units
  let length := units.length
  let first ← relativeIndex length (args.headD .undef)
  let last ← match args[1]?.getD .undef with
    | .undef => pure length
    | arg => relativeIndex length arg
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
