module

import EditorInit.PageReads

public section

open CoreJS EditorInit

private def readPage (d : Deployment) (r : HostRef) : Option HostValue :=
  let w := startupWorld d.window World.probe
  (w.hostRef r w.init).map Prod.fst

def main : IO Unit := do
  let read := readPage {}
  for name in ["globalThis", "self", "window", "top"] do
    unless read (.binding name) == some (.identity "window") do
      throw (IO.userError s!"wrong identity for {name}")
  unless read (.binding "Error") == read (.property "window" "Error") &&
      read (.binding "Error") == some (.identity "%Error%") &&
      read (.importMeta "env") == some .undef && (read (.importMeta "url")).isNone do
    throw (IO.userError "unexpected Error binding or import.meta observation")
  let clipboard : HostRef := .property "navigator" "clipboard"
  let features : ClipboardFeatures := ⟨true, false, false, false, false, false⟩
  unless (read clipboard).isNone &&
      readPage { window := { editorWindow with clipboard := some features } } clipboard == some (.identity "clipboard") &&
      (readPage { window := { editorWindow with clipboard := some {features with available := false} } } clipboard).isNone do
    throw (IO.userError "clipboard identity disagrees with the deployment")
  unless (read (.property "unmeasured" "assign")).isNone && (read (.binding "unmeasured")).isNone do
    throw (IO.userError "unmeasured name received a value")

end
