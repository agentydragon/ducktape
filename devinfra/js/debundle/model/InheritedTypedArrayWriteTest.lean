module

import EsmSplit.CoreJS.Machine.Machine
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup

public section

open CoreJS

private def writeChild (key : String) : M ECMAScriptStartup.world Bool := do
  let ctor := Val.obj (integerViewConstructor .uint8)
  let .obj view ← Machine.construct 100 ctor ctor [.num 1] | unknown "expected a Uint8Array"
  let parent ← alloc { proto := some view, props := [] }
  let child ← alloc { proto := some parent, props := [] }
  setProp (Machine.call 100) (.obj child) (.str key) (.num 9)
  unless (← getProp (Machine.call 100) (.obj view) (.str "0")) == .num 0 do
    unknown "an inherited write changed the view"
  return (← readOwnProperty child (.str key)).isSome

def main : IO Unit := do
  for key in ["0", "1", "-0", "-1", "1.5", "01", "name"] do
    match writeChild key { initialState ECMAScriptStartup.world 1 [] with region := 1 } with
    | .ok own _ => IO.println s!"{key} {own}"
    | _ => throw (IO.userError s!"assignment to {key} did not complete")

end
