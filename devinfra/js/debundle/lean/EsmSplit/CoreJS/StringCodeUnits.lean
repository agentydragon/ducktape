module

public import EsmSplit.CoreJS.Value

@[expose] public section

namespace CoreJS

def sliceBound (length : Nat) (arg : Primitive) : Except Abort Nat := do
  let n ← toNumber arg.val
  if n.isInf then return if n < 0 then 0 else length
  let index := Num.truncInt n
  return if index < 0 then (Int.ofNat length + index).toNat else min length index.toNat

/-- Slice the original code units, including boundaries inside surrogate pairs. -/
def stringSlice (text : JSString) (args : List Primitive) : Except Abort JSString := do
  let units := text.units
  let length := units.length
  let first ← sliceBound length (args.headD .undef)
  let last ← match args[1]?.getD .undef with
    | .undef => pure length
    | arg => sliceBound length arg
  return JSString.ofUnits ((units.drop first).take (last - first))

/-- String.fromCharCode converts each argument to Uint16, retaining unpaired surrogates. -/
def stringFromCharCode (args : List Primitive) : Except Abort JSString := do
  let units ← args.mapM fun p => do
    let n ← toNumber p.val
    return (Num.toUint32 n).toUInt16
  return JSString.ofUnits units

end CoreJS

end
