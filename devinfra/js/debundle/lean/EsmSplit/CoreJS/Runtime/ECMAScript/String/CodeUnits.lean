module

public import EsmSplit.CoreJS.Runtime.Coercion

@[expose] public section

namespace CoreJS

/-- Slice the original code units, including boundaries inside surrogate pairs. -/
def stringSlice (text : JSString) (args : List Primitive) : Except Abort JSString := do
  let units := text.units
  let length := units.length
  let first ← relativeIndex length (args.headD .undef)
  let last ← match args[1]?.getD .undef with
    | .undef => pure length
    | arg => relativeIndex length arg
  return JSString.ofUnits ((units.drop first).take (last - first))

/-- ToIntegerOrInfinity clamped to [0, length], as in
[String.prototype.substring](https://tc39.es/ecma262/#sec-string.prototype.substring).
Primitive inputs need no user-defined conversion. -/
def stringBound (length : Nat) (arg : Primitive) : Except Abort Nat := do
  let n ← toNumber arg.val
  return if n.isInf then (if n < 0 then 0 else length) else min length (Num.truncInt n).toNat

/-- [StringIndexOf](https://tc39.es/ecma262/#sec-stringindexof) from a clamped code unit
index. Check the empty suffix too: an empty needle matches at the end. -/
def stringIndexOf (source needle : List UInt16) (start : Nat) : Option Nat :=
  search (source.drop start) start
where
  search (rest : List UInt16) (i : Nat) : Option Nat :=
    if needle.isPrefixOf rest then some i
    else match rest with
      | [] => none
      | _ :: tail => search tail (i + 1)

/-- Clamp endpoints to the string and swap reversed bounds, preserving individual UTF-16 code units. -/
def stringSubstring (text : JSString) (args : List Primitive) : Except Abort JSString := do
  let units := text.units
  let length := units.length
  let first ← stringBound length (args.headD .undef)
  let last ← match args[1]?.getD .undef with
    | .undef => pure length
    | arg => stringBound length arg
  return JSString.ofUnits ((units.drop (min first last)).take (max first last - min first last))

/-- String.fromCharCode converts each argument to Uint16, retaining unpaired surrogates. -/
def stringFromCharCode (args : List Primitive) : Except Abort JSString := do
  let units ← args.mapM fun p => do
    let n ← toNumber p.val
    return (Num.toUint32 n).toUInt16
  return JSString.ofUnits units

end CoreJS

end
