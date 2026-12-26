module

public import EsmSplit.CoreJS.Runtime.Web.Names
public import EsmSplit.CoreJS.Runtime.ECMAScript.Premises
public import EsmSplit.CoreJS.Runtime.Web.DOMException
public import EsmSplit.CoreJS.Runtime.Web.MutationObserver
public import EsmSplit.CoreJS.Runtime.Web.Window.Globals
public import EsmSplit.CoreJS.Runtime.Web.Window.Standard

@[expose] public section

namespace CoreJS.HostPremises

/-- Window functions whose availability and identity are observed at startup. -/
def windowFeatureFunctions : List String := ["atob", "btoa", "WebSocket", MutationObserver.identity]

/-- A standard page whose globals are untouched. The generated table says which globals exist and their types.
What a call of one does needs its own model. A global that needs a secure context or that only some browsers
have, such as `showSaveFilePicker`, needs separate deployment evidence. -/
def windowStartup : HostPremises := Id.run do
  -- Every major browser has `reportError`, but web-features does not list it.
  let functions := sameNames ("reportError" :: StandardWindow.functions.filter (· != "DOMException")) ++
    [("DOMException", DOMException.identity)] ++
    StandardWindow.eventTargetOperations.map fun name => (name, "EventTarget.prototype." ++ name)
  let objects := sameNames StandardWindow.objects
  let aliases := ("frames" :: BrowserGlobals.aliases).map fun name => (name, "window")
  let globals := aliases ++ objects ++ functions
  let windowMembers := globals ++
    ecmascriptBindings.filter (fun (name, _) => ["Object", "Error", "Promise"].contains name)
  let performanceNow := WebName.performanceNow
  return {
    typeofBindings := types .function windowFeatureFunctions
    typeofIdentities := types .object ("window" :: objects.map Prod.snd) ++
      types .function (functions.map Prod.snd ++ [MutationObserver.observe, performanceNow] ++
        DOMException.getters.map Prod.snd)
    refs := bindings globals ++ (windowMembers.map fun (k,id) => (.property "window" k, .identity id)) ++
      [(.property "document" "getElementById", .identity WebName.documentGetElementById),
       (.property "document" "nodeType", .number 0x4022000000000000),
       (.property "performance" "now", .identity performanceNow),
       (.property "HTMLCanvasElement" "prototype", .identity "HTMLCanvasElement.prototype"),
       (.property DOMException.identity "prototype", .identity DOMException.prototypeHandle)] ++
      ["addEventListener", "removeEventListener"].filterMap fun key =>
        (WebName.eventTargetMember key).map fun identity => (.property "document" key, .identity identity) }

end CoreJS.HostPremises

end
