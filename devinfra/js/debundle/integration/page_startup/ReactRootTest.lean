module

import PageStartup.Page

public section

open CoreJS PageStartup ReactRoot Debundle.Checker

def main : IO Unit := do
  let half : UInt64 := 0x3fe0000000000000
  let quarter : UInt64 := 0x3fd0000000000000
  let replay : StartupReplay := {
    random := #[half, quarter]
    numberFormatting := #[⟨half, 36, "0.i"⟩, ⟨quarter, 36, "0.9"⟩] }
  let world := basePage replay
  let getExpando (s : PageState) (owner key : String) :=
    (world.hostGetValue (.embedder owner) key s).map Prod.fst
  let container := "__reactContainer$i"
  let listening := "_reactListening9"

  for (owner, key) in [("root", container), ("root", listening), ("document", listening)] do
    let some (.prim .undef) := getExpando world.init owner key |
      throw (IO.userError s!"expected {owner}.{key} to start undefined")
  let some (.ret .undef, fiber) := world.hostSet (.embedder "root") container (.handle 17 false) world.init |
    throw (IO.userError "root container write failed")
  let some (.ret .undef, root) := world.hostSet (.embedder "root") listening (.prim (.bool true)) fiber |
    throw (IO.userError "root listening write failed")
  let some (.prim .undef) := getExpando root "document" listening |
    throw (IO.userError "setting the root also changed the document")
  let some (.ret .undef, marked) := world.hostSet (.embedder "document") listening (.prim (.bool true)) root |
    throw (IO.userError "document listening write failed")
  let some (.handle 17) := getExpando marked "root" container |
    throw (IO.userError "the root returned a different fiber")
  unless ReactRoot.containerObject replay marked.toWindow do throw (IO.userError "fiber callability changed")
  let some (.ret .undef, replaced) := world.hostSet (.embedder "root") container (.handle 18 true) marked |
    throw (IO.userError "root replacement failed")
  let some (.handle 18) := getExpando replaced "root" container |
    throw (IO.userError "the replacement kept the old fiber handle")
  if ReactRoot.containerObject replay replaced.toWindow then
    throw (IO.userError "a callable replacement inherited the old fiber's classification")
  for owner in ["root", "document"] do
    let some (.prim (.bool true)) := getExpando marked owner listening |
      throw (IO.userError s!"{owner} lost its listening flag")

  for (owner, key) in [("document", container), ("window", listening), ("root", "__reactContainer$other")] do
    unless (getExpando marked owner key).isNone do throw (IO.userError s!"accepted {owner}.{key}")
  unless (world.hostSet (.embedder "window") listening (.prim (.bool true)) world.init).isNone &&
      (world.hostSet (.embedder "document") container (.handle 17 false) world.init).isNone &&
      (world.hostSet (.embedder "root") container (.prim .undef) world.init).isNone do
    throw (IO.userError "accepted an unsupported marker write")
  let empty := basePage {}
  let partialWorld := basePage {random := #[half]}
  unless (empty.hostGetValue (.embedder "root") container empty.init).isNone &&
      (empty.hostSet (.embedder "root") container (.handle 17 false) empty.init).isNone &&
      (partialWorld.hostSet (.embedder "root") listening (.prim (.bool true)) partialWorld.init).isNone do
    throw (IO.userError "accepted a marker without its random sample")

end
