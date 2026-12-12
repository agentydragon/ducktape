module

import EsmSplit.CoreJS.Eval

public section

open CoreJS

private def metadataWorld (answered : Bool) : World where
  σ := List HostRef
  init := []
  step := fun _ _ _ state => (.unknown "unexpected host function", state)
  talk := fun _ state => (.unknown "unexpected opaque code", state)
  hostRef := fun
    | .property "backing" "length", requests =>
      if answered then
        some (.number 0x4000000000000000, requests ++ [.property "backing" "length"])
      else
        none
    | _, _ => none

private def readViewLength (answered : Bool) : M (metadataWorld answered) Val := do
  let view ← alloc { proto := none, props := [], integerView := some ⟨"backing", 2, .uint8⟩ }
  hostCall "get TypedArray.prototype.length" (.obj view) []

private def answerCommitsHostState : Bool :=
  let world := metadataWorld true
  match readViewLength true (initialState world 0 []) with
  | .ok (.num _) state =>
    decide ((show List HostRef from state.world.state) = [.property "backing" "length"])
  | _ => false

private def missingReplyKeepsState : Bool :=
  let world := metadataWorld false
  match readViewLength false (initialState world 0 []) with
  | .unknown (.model "unsupported typed array metadata length") state =>
    decide ((show List HostRef from state.world.state) = [])
  | _ => false

def main : IO Unit := do
  unless answerCommitsHostState && missingReplyKeepsState do
    throw (IO.userError "typed-array metadata answers did not preserve the world transition")

end
