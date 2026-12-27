module

public import CoreJS.Runtime.Web.Names
public import CoreJS.Runtime.ECMAScript.Premises
public import CoreJS.Runtime.Web.DOMException
public import CoreJS.Runtime.Web.MutationObserver
public import CoreJS.Runtime.Web.Window.Standard

@[expose] public section

namespace CoreJS.HostPremises

/-- Window functions whose availability and identity are observed at startup. -/
def windowFeatureFunctions : List String := ["atob", "btoa", "WebSocket", MutationObserver.identity]

/-- A standard page whose globals are untouched. The generated table says which globals exist and their types.
What a call of one does needs its own model. A global that needs a secure context or that only some browsers
have, such as `showSaveFilePicker`, needs separate deployment evidence. -/
def windowStartup : HostPremises := Id.run do
  -- Every major browser has `reportError`, but web-features does not list it.
  let functions := sameNames ("reportError" :: StandardWindow.functions) ++
    StandardWindow.eventTargetOperations.map fun name => (name, HostIdentity.embedder ("EventTarget.prototype." ++ name))
  let objects := sameNames StandardWindow.objects
  let aliases := ["frames", "window", "globalThis", "self"].map fun name => (name, HostIdentity.embedder "window")
  let globals := aliases ++ objects ++ functions
  let windowMembers := globals ++
    ecmascriptBindings.filter (fun (name, _) => ["Object", "Error", "Promise"].contains name)
  let performanceNow := WebName.performanceNow
  return {
    typeofBindings := types .function windowFeatureFunctions
    typeofIdentities := types .object (.embedder "window" :: objects.map Prod.snd) ++
      types .function (functions.map Prod.snd ++ [.embedder MutationObserver.observe, .embedder performanceNow] ++
        DOMException.getters.map (HostIdentity.embedder ·.2))
    refs := bindings globals ++ (windowMembers.map fun (k,id) => (.property (.embedder "window") k, .identity id)) ++
      [(.property (.embedder "document") "getElementById", .identity (.embedder WebName.documentGetElementById)),
       (.property (.embedder "document") "nodeType", .number 0x4022000000000000),
       (.property (.embedder "performance") "now", .identity (.embedder performanceNow)),
       (.property (.embedder "HTMLCanvasElement") "prototype", .identity (.embedder "HTMLCanvasElement.prototype")),
       (.property DOMException.identity "prototype", .identity DOMException.prototypeHandle)] ++
      ["addEventListener", "removeEventListener"].filterMap fun key =>
        (WebName.eventTargetMember key).map fun identity => (.property (.embedder "document") key, .identity (.embedder identity)) }

end CoreJS.HostPremises

end
