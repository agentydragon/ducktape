module

import EditorInit.ReactRoot

public section

open CoreJS EditorInit ReactRoot

def main : IO Unit := do
  let half : RandomDraw := ⟨0x3fe0000000000000, "0.i"⟩
  let deployment : Deployment := { random := #[half, ⟨0x3fd0000000000000, "0.9"⟩] }
  let container := "__reactContainer$i"
  let listening := "_reactListening9"

  for (owner, key) in [("root", container), ("root", listening), ("document", listening)] do
    let some (.prim .undef) := getExpando deployment {} owner key |
      throw (IO.userError s!"expected {owner}.{key} to start undefined")
  let some (.ret .undef, fiber) := setExpandoHandle deployment {} "root" container 17 false |
    throw (IO.userError "root container write failed")
  let some (.ret .undef, root) := setExpandoPrimitive deployment fiber "root" listening (.bool true) |
    throw (IO.userError "root listening write failed")
  let some (.prim .undef) := getExpando deployment root "document" listening |
    throw (IO.userError "setting the root also changed the document")
  let some (.ret .undef, marked) := setExpandoPrimitive deployment root "document" listening (.bool true) |
    throw (IO.userError "document listening write failed")
  let some (.handle 17) := getExpando deployment marked "root" container |
    throw (IO.userError "the root returned a different fiber")
  unless marked.rootContainer == some (17, false) do throw (IO.userError "fiber callability changed")
  for owner in ["root", "document"] do
    let some (.prim (.bool true)) := getExpando deployment marked owner listening |
      throw (IO.userError s!"{owner} lost its listening flag")

  for (owner, key) in [("document", container), ("window", listening), ("root", "__reactContainer$other")] do
    unless (getExpando deployment marked owner key).isNone do throw (IO.userError s!"accepted {owner}.{key}")
  unless (setExpandoPrimitive deployment {} "window" listening (.bool true)).isNone &&
      (setExpandoHandle deployment {} "document" container 17 false).isNone &&
      (setExpandoPrimitive deployment {} "root" container .undef).isNone do
    throw (IO.userError "accepted an unsupported marker write")
  unless (getExpando {} {} "root" container).isNone &&
      (setExpandoHandle {} {} "root" container 17 false).isNone &&
      (setExpandoPrimitive { random := #[half] } {} "root" listening (.bool true)).isNone do
    throw (IO.userError "accepted a marker without its random sample")

end
