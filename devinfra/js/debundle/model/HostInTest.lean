module

import CoreJS.Runtime.Property.Access
import CoreJS.Modules.ProgramLink

public section

open CoreJS

private def isWindowIdentity : HostIdentity → Bool
  | .embedder name => name == "window" || name.startsWith "window:"
  | _ => false

private def observed : World :=
  { World.probe with
    hostInObject := isWindowIdentity
    hostIn := fun name key state =>
      if !isWindowIdentity name then none
      else if key == "top" || key == "ResizeObserver" then some (true, state)
      else if key == "showOpenFilePicker" then some (false, state)
      else none }

private def getter : Obj :=
  { proto := none,
    props := [(.str "getter", .accessor (.host (.embedder "throws if read")) .undef true true)] }

private def showResult (m : M observed Val) : String :=
  match m (initialState observed 1 []) with
  | .ok (.bool value) _ => toString value
  | .unknown .. => "unknown"
  | .throw (.error .type _) _ => "TypeError"
  | _ => "unexpected"

private def inherited : M observed Val := do
  let prototype ← alloc
    { proto := none, props := [(.str "inherited", .data (.num 1) true true true)] }
  let receiver ← alloc { proto := some prototype, props := [] }
  hasProp (.str "inherited") (.obj receiver)

private def accessor : M observed Val := do
  let receiver ← alloc getter
  hasProp (.str "getter") (.obj receiver)

def main : IO Unit := do
  let checks :=
    [hasProp (.str "top") (.host (.embedder "window")),
      hasProp (.str "showOpenFilePicker") (.host (.embedder "window")),
      hasProp (.str "ResizeObserver") (.host (.embedder "window")),
      inherited, accessor,
      hasProp (.str "top") (.host (.embedder "window:element:7")),
      hasProp (.str "unrelated") (.host (.embedder "window")),
      hasProp (.str "top") (.host (.embedder "other")),
      hasProp (.host (.embedder "key with side effects")) (.num 3)]
  IO.println (String.intercalate "\n" (checks.map showResult))

end
