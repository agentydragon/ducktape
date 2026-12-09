module

public import EsmSplit.CoreJS.Runtime.ECMAScript.Premises

@[expose] public section

namespace CoreJS.HostPremises

/-- Window functions whose availability and identity are observed at startup. -/
def windowFeatureFunctions : List String := ["atob", "btoa", "WebSocket", "MutationObserver"]

/-- Selected Web APIs in a Window deployment. Optional capabilities such as
Worker and clipboard availability still require separate deployment evidence. -/
def windowStartup : HostPremises := Id.run do
  let functions := ["reportError", "setTimeout", "clearTimeout", "queueMicrotask", "MessageChannel",
    "AbortController", "requestAnimationFrame", "HTMLCanvasElement"] ++ windowFeatureFunctions
  let objects := ["document", "location", "navigator", "performance"]
  let aliases := HostProfile.aliases.map fun n => (n, "window")
  let globals := aliases ++ sameNames (objects ++ functions) ++ [("DOMException", DOMException.identity)]
  let windowMembers := aliases ++ sameNames ["document", "location", "navigator", "queueMicrotask",
    "AbortController", "requestAnimationFrame"] ++ sameNames windowFeatureFunctions ++ [("DOMException", DOMException.identity)] ++
      ecmascriptBindings.filter (fun (name, _) => ["Object", "Error", "Promise"].contains name)
  let typed := fun (t : TypeofTag) (names : List String) => names.map fun n => (n,t.text)
  return {
    typeofBindings := typed .function windowFeatureFunctions
    typeofIdentities := typed .object ("window" :: objects) ++ typed .function (functions ++ [DOMException.identity,
      "MutationObserver.prototype.observe", "Performance.prototype.now", "get DOMException.prototype.code", "get DOMException.prototype.name",
      "get DOMException.prototype.message"])
    refs := bindings globals ++ (windowMembers.map fun (k,id) => (.property "window" k, .identity id)) ++
      [(.property "document" "getElementById", .identity "Document.prototype.getElementById"),
       (.property "document" "nodeType", .number 0x4022000000000000),
       (.property "performance" "now", .identity "Performance.prototype.now"),
       (.property "HTMLCanvasElement" "prototype", .identity "HTMLCanvasElement.prototype")] ++
      (["window", "document"].flatMap fun owner => ["addEventListener", "removeEventListener"].map fun k =>
        (.property owner k, .identity s!"EventTarget.prototype.{k}")) }

end CoreJS.HostPremises

end
