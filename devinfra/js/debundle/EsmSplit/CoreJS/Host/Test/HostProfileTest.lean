module

import EsmSplit.CoreJS.Host.HostProfile

public section

open CoreJS

private def require (condition : Bool) (message : String) : IO Unit :=
  unless condition do
    throw (IO.userError message)

def main : IO Unit := do
  require ((IntrinsicIdentity.member "Array.prototype" "includes").handle == "Array.prototype.includes")
    "includes lookup must reach its existing host handler"
  require ((IntrinsicIdentity.member "Array.prototype" "slice").handle == "%Array.prototype.slice%")
    "slice lookup must reach its existing host handler"
  require ((IntrinsicIdentity.member "Number" "parseInt").handle == "parseInt")
    "Number.parseInt must retain the global function identity"
  for name in BrowserGlobals.aliases ++ BrowserGlobals.functions ++ BrowserGlobals.objects do
    require (HostProfile.browserPage.readsBinding name)
      s!"browser-page stopped lowering the catalog binding {name} as a world read"
    require (HostProfile.browserPage.observesGlobalTypeof name)
      s!"browser-page stopped lowering typeof {name} as a world observation"
  for name in BrowserGlobals.shims do
    require (!HostProfile.browserPage.readsBinding name)
      s!"browser-page started lowering the opaque shim {name} as a world read"
    require (HostProfile.browserPage.observesGlobalTypeof name)
      s!"browser-page stopped lowering typeof {name} as a world observation"
  require (HostProfile.browserPage.readsBinding "Object") "Object must remain a browser world read"
  require (HostProfile.browserPage.readsBinding "Math") "Math must remain a browser world read"
  require (HostProfile.browserPage.readsBinding "Array") "Array must remain a browser world read"
  require (HostProfile.browserPage.readsBinding "parseFloat") "parseFloat must remain a browser world read"
  require (HostProfile.browserPage.readsBinding "parseInt") "parseInt must remain a browser world read"
  require (HostProfile.ecmascript.readsBinding "Object") "ecmascript must retain the Object read"
  require (HostProfile.ecmascript.readsBinding "Symbol") "ecmascript must retain the Symbol read"
  require (!HostProfile.ecmascript.readsBinding "Array") "ecmascript must not recognize Array"
  require (HostProfile.worldReferences.readsBinding "Object") "world-references must retain catalog reads"
  require (!HostProfile.browserPage.readsBinding "undefined") "undefined must remain a literal"
