module

import EsmSplit.CoreJS.Runtime.ECMAScript.BigInt

public section

def main (args : List String) : IO Unit := do
  for arg in args do
    let (result, error) ← match arg.toList with
      | 's' :: chars => pure (CoreJS.BigInt.ofString? (String.ofList chars), "SyntaxError")
      | 'n' :: bits => do
        let some raw := (String.ofList bits).toNat? | throw (IO.userError "expected IEEE bits")
        pure (CoreJS.BigInt.ofNumber? (Float.ofBits raw.toUInt64), "RangeError")
      | _ => throw (IO.userError "expected string or number")
    IO.println ((result.map toString).getD error)

end
