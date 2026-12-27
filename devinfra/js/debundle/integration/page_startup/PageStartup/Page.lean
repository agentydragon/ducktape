module

public import PageStartup.PageReads
public import PageStartup.ReactRoot

public section

open CoreJS Debundle.Checker

namespace PageStartup

/-- Window, Document and CSSOM members the pinned Chromium deployment observed. -/
def domFeatures : DOM.Features := {
  window := [("Element", .interfaceObject), ("AnimationEvent", .interfaceObject),
    ("TransitionEvent", .interfaceObject), ("CompositionEvent", .presence true), ("TextEvent", .presence true),
    ("netscape", .presence false), ("top", .presence true), ("showOpenFilePicker", .presence true),
    ("ResizeObserver", .presence true)]
  document := [("oninput", true), ("ontouchend", false), ("documentMode", false)]
  inlineStyle := [("animation", true), ("WebkitAnimation", true), ("transition", true),
    ("WebkitTransition", true), ("MozAnimation", false), ("MozTransition", false)]
  nativeReplaceChildren := true }
abbrev PageState := HostPremises.Realm (HostPremises.Realm ReplayWindowState)

/-- The pinned HTML's declarative additions to the standard startup realm. -/
def pageConfig (replay : StartupReplay) : Startup.Config := {
  dom := domFeatures
  errorRealm := some .chromium
  root := some ({ domId := "root", hostIdentity := .embedder "root" } : Startup.RootElement)
  readOnlyRefs := [(.property (.embedder "window") "PAGE_EXPORT_SOURCE", .undef)]
  readOnlyValues := [(("window", "PAGE_ASSET_PATH"), .str "/")]
  undefinedGlobals := ["define", "exports", "module", "global", "setImmediate", "__REACT_DEVTOOLS_GLOBAL_HOOK__"]
  expandos := ReactRoot.expandos replay
  recordListenerArguments := true }

@[expose] def basePage (replay : StartupReplay) : World :=
  Startup.worldWith (pageConfig replay) ({replay with numericTupleSort := true} : StartupReplay).services

@[expose] def page (origin : String) (replay : StartupReplay) : World :=
  startupWorld { pageWindow with origin := some origin } (basePage replay)

end PageStartup

end
