module

import PageStartup.PageReads

public section

open CoreJS PageStartup

private def readPage (window : WindowEnvironment) (r : HostRef) : Option HostValue :=
  let w := startupWorld window World.probe
  (w.hostRef r w.init).map Prod.fst

def main : IO Unit := do
  let read := readPage pageWindow
  for name in ["globalThis", "self", "window", "top"] do
    unless read (.binding name) == some (.identity (.embedder "window")) do
      throw (IO.userError s!"wrong identity for {name}")
  unless read (.binding "Error") == read (.property (.embedder "window") "Error") &&
      read (.binding "Error") == some (.identity (.intrinsic ⟨"%Error%"⟩)) &&
      read (.importMeta "env") == some .undef && (read (.importMeta "url")).isNone do
    throw (IO.userError "unexpected Error binding or import.meta observation")
  let clipboard : HostRef := .property (.embedder "navigator") "clipboard"
  let features : ClipboardFeatures := { available := true }
  unless (read clipboard).isNone &&
      readPage { pageWindow with clipboard := some features } clipboard == some (.identity (.embedder "clipboard")) &&
      (readPage { pageWindow with clipboard := some {features with available := false} } clipboard).isNone do
    throw (IO.userError "clipboard identity disagrees with the deployment")
  unless (read (.property (.embedder "unmeasured") "assign")).isNone && (read (.binding "unmeasured")).isNone do
    throw (IO.userError "unmeasured name received a value")

end
