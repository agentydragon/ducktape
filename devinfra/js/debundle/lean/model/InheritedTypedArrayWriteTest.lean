module

import EsmSplit.CoreJS.Eval

public section

open CoreJS

private def writeChild (key : String) : M World.probe Bool := do
  let view ← alloc { proto := none, props := [], integerView := some ⟨"bytes", 1, .uint8⟩ }
  let parent ← alloc { proto := some view, props := [] }
  let child ← alloc { proto := some parent, props := [] }
  setProp (callFn 100) (.obj child) (.str key) (.num 9)
  return (← readOwnProperty child (.str key)).isSome

def main : IO Unit := do
  for key in ["0", "1", "-0", "-1", "1.5", "01", "name"] do
    match writeChild key { initialState World.probe 1 [] with region := 1 } with
    | .ok own _ => IO.println s!"{key} {own}"
    | _ => throw (IO.userError s!"assignment to {key} did not complete")

end
