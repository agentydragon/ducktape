module

import CoreJS.Runtime.Property.Basic
import CoreJS.Modules.ProgramLink

public section

open CoreJS

private def key := PropertyKey.str "x"
private def noCall : Call World.probe := fun _ _ _ => unknown "unexpected accessor invocation"

private def checkReceiver : M World.probe Bool := do
  let parent ← alloc { proto := none, props := [(key, .data (.num 1) true false false)] }
  let target ← alloc { proto := some parent, props := [] }
  let receiver ← alloc { proto := none, props := [] }
  let applied ← setFromResult noCall target (.obj receiver) key (.num 2)
  let inherited ← readOwnProperty parent key
  let own ← readOwnProperty receiver key
  let targetOwn ← readOwnProperty target key
  let locked ← alloc { proto := none, props := [(key, .data (.num 8) false false false)] }
  let refused ← setFromResult noCall target (.obj locked) key (.num 2)
  let lockedValue ← readOwnProperty locked key
  let frozen ← alloc { proto := none, props := [], extensible := false }
  let frozenWrite ← setFromResult noCall target (.obj frozen) key (.num 2)
  return applied && !refused && !frozenWrite && targetOwn.isNone &&
    inherited == some (.data (.num 1) true false false) &&
    own == some (.data (.num 2) true true true) &&
    lockedValue == some (.data (.num 8) false false false)

private def throwingSetter : M World.probe Bool := do
  let receiver ← alloc { proto := none, props := [] }
  let parent ← alloc { proto := none, props := [(key, .accessor .undef (.host (.embedder "setter")) true true)] }
  let target ← alloc { proto := some parent, props := [] }
  let call : Call World.probe := fun f this args => do
    if f == .host (.embedder "setter") && this == .obj receiver && args == [.num 2] then
      throwErr .type "from setter"
    else unknown "incorrect setter invocation"
  setFromResult call target (.obj receiver) key (.num 2)

def main : IO Unit := do
  let state := { initialState World.probe 1 [] with region := 1 }
  match checkReceiver state with
  | .ok true _ => pure ()
  | _ => throw (IO.userError "ordinary write result or receiver descriptor disagrees")
  match throwingSetter state with
  | .throw (.error .type "from setter") _ => pure ()
  | _ => throw (IO.userError "the setter's exception did not propagate")

end
