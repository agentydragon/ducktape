module

public import EsmSplit.CoreJS.Runtime.Web.Names
public import EsmSplit.CoreJS.Runtime.ECMAScript.Premises
public import EsmSplit.CoreJS.Runtime.Web.DOMException
public import EsmSplit.CoreJS.Runtime.Web.MutationObserver
public import EsmSplit.CoreJS.Runtime.Web.Window.Globals

@[expose] public section

namespace CoreJS.HostPremises

/-- Window functions whose availability and identity are observed at startup. -/
def windowFeatureFunctions : List String := ["atob", "btoa", "WebSocket", MutationObserver.identity]

/-- Selected Web APIs in a Window deployment. Optional capabilities such as
Worker and clipboard availability still require separate deployment evidence.
The Window assumes a stable console object and log method; dispatch handles
only direct primitive logging. These identities do not apply to the default world. -/
def windowStartup : HostPremises := Id.run do
  let functions := sameNames ["reportError", "setTimeout", "clearTimeout", WebName.queueMicrotask, WebName.messageChannel,
    WebName.abortController, WebName.requestAnimationFrame, "HTMLCanvasElement"] ++ sameNames windowFeatureFunctions ++
      [("DOMException", DOMException.identity)]
  let objects := sameNames ["document", "location", "navigator", "performance", "console"]
  let aliases := BrowserGlobals.aliases.map fun name => (name, "window")
  let globals := aliases ++ objects ++ functions
  let windowKeys := BrowserGlobals.aliases ++ ["document", "location", "navigator", "console", WebName.queueMicrotask,
    WebName.abortController, WebName.requestAnimationFrame] ++ windowFeatureFunctions ++ ["DOMException"]
  let windowMembers := globals.filter (fun (name, _) => windowKeys.contains name) ++
    ecmascriptBindings.filter (fun (name, _) => ["Object", "Error", "Promise"].contains name)
  let performanceNow := WebName.performanceNow
  return {
    typeofBindings := types .function windowFeatureFunctions
    typeofIdentities := types .object ("window" :: objects.map Prod.snd) ++
      types .function (functions.map Prod.snd ++ [MutationObserver.observe, performanceNow, WebName.consoleLog] ++
        DOMException.getters.map Prod.snd)
    refs := bindings globals ++ (windowMembers.map fun (k,id) => (.property "window" k, .identity id)) ++
      [(.property "document" "getElementById", .identity WebName.documentGetElementById),
       (.property "document" "nodeType", .number 0x4022000000000000),
       (.property "console" "log", .identity WebName.consoleLog),
       (.property "performance" "now", .identity performanceNow),
       (.property "HTMLCanvasElement" "prototype", .identity "HTMLCanvasElement.prototype"),
       (.property DOMException.identity "prototype", .identity DOMException.prototypeHandle)] ++
      (["window", "document"].flatMap fun owner => ["addEventListener", "removeEventListener"].filterMap fun key =>
        (WebName.eventTargetMember key).map fun identity => (.property owner key, .identity identity)) }

end CoreJS.HostPremises

end
