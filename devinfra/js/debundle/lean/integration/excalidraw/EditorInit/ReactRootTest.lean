module

import EditorInit.Page

public section

open CoreJS EditorInit ReactRoot

def main : IO Unit := do
  let half : Startup.RandomDraw := ⟨0x3fe0000000000000, "0.i"⟩
  let deployment : Deployment := { random := #[half, ⟨0x3fd0000000000000, "0.9"⟩] }
  let world := basePage deployment
  let getExpando (s : PageState) (owner key : String) :=
    (world.hostGetValue owner key s).map Prod.fst
  let setExpandoHandle (s : PageState) (owner key : String) (handle : Nat) (callable : Bool) :=
    world.hostSetHandle owner key handle callable s
  let setExpandoPrimitive (s : PageState) (owner key : String) (value : Primitive) :=
    world.hostSet owner key value s
  let container := "__reactContainer$i"
  let listening := "_reactListening9"

  for (owner, key) in [("root", container), ("root", listening), ("document", listening)] do
    let some (.prim .undef) := getExpando {} owner key |
      throw (IO.userError s!"expected {owner}.{key} to start undefined")
  let some (.ret .undef, fiber) := setExpandoHandle {} "root" container 17 false |
    throw (IO.userError "root container write failed")
  let some (.ret .undef, root) := setExpandoPrimitive fiber "root" listening (.bool true) |
    throw (IO.userError "root listening write failed")
  let some (.prim .undef) := getExpando root "document" listening |
    throw (IO.userError "setting the root also changed the document")
  let some (.ret .undef, marked) := setExpandoPrimitive root "document" listening (.bool true) |
    throw (IO.userError "document listening write failed")
  let some (.handle 17) := getExpando marked "root" container |
    throw (IO.userError "the root returned a different fiber")
  unless ReactRoot.containerObject deployment marked do throw (IO.userError "fiber callability changed")
  for owner in ["root", "document"] do
    let some (.prim (.bool true)) := getExpando marked owner listening |
      throw (IO.userError s!"{owner} lost its listening flag")

  for (owner, key) in [("document", container), ("window", listening), ("root", "__reactContainer$other")] do
    unless (getExpando marked owner key).isNone do throw (IO.userError s!"accepted {owner}.{key}")
  unless (setExpandoPrimitive {} "window" listening (.bool true)).isNone &&
      (setExpandoHandle {} "document" container 17 false).isNone &&
      (setExpandoPrimitive {} "root" container .undef).isNone do
    throw (IO.userError "accepted an unsupported marker write")
  let empty := basePage {}
  let partialWorld := basePage {random := #[half]}
  unless (empty.hostGetValue "root" container {}).isNone &&
      (empty.hostSetHandle "root" container 17 false {}).isNone &&
      (partialWorld.hostSet "root" listening (.bool true) {}).isNone do
    throw (IO.userError "accepted a marker without its random sample")

end
