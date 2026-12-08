import EsmSplit.CoreJS.ECMAScriptRealm

/-! Stable reads of the listed Web APIs on a Window. Deployments opt in to this
surface. Embedding, shims, permissions, DOM contents and event state are not
properties of a Window realm in general. -/

namespace CoreJS.BrowserWindowRealm

private def functions :=
  ["reportError", "setTimeout", "clearTimeout", "queueMicrotask", "MessageChannel",
    "AbortController", "requestAnimationFrame", "HTMLCanvasElement"]

private def binding (n : String) : Option String :=
  if HostProfile.aliases.contains n then some "window"
  else if n == "DOMException" then some "%DOMException%"
  else if ["document", "location", "navigator", "performance"].contains n || functions.contains n then some n
  else none

private def read : HostRef → Option HostValue
  | .binding n => (binding n).map .identity
  | .property "window" "Object" => ECMAScriptRealm.observations.read (.binding "Object")
  | .property "window" "Error" => ECMAScriptRealm.observations.read (.binding "Error")
  | .property "window" "Promise" => ECMAScriptRealm.observations.read (.binding "Promise")
  | .property "window" k => do
    guard (["window", "self", "globalThis", "document", "location", "navigator",
      "queueMicrotask", "DOMException", "AbortController", "requestAnimationFrame"].contains k)
    return .identity (← binding k)
  | .property "document" "getElementById" => some (.identity "Document.prototype.getElementById")
  | .property "document" "nodeType" => some (.number 0x4022000000000000)
  | .property "HTMLCanvasElement" "prototype" => some (.identity "HTMLCanvasElement.prototype")
  | .property "performance" "now" => some (.identity "Performance.prototype.now")
  | .property owner key => do
    guard (["window", "document"].contains owner && ["addEventListener", "removeEventListener"].contains key)
    return .identity s!"EventTarget.prototype.{key}"
  | _ => none

private def hostTypeof (id : String) : Option String :=
  if functions.contains id || ["%DOMException%", "Performance.prototype.now",
      "get DOMException.prototype.code", "get DOMException.prototype.name",
      "get DOMException.prototype.message"].contains id then some "function"
  else if ["window", "document", "location", "navigator", "performance"].contains id then some "object"
  else none

def observations : RealmObservations where
  read := read
  hostTypeof := hostTypeof
  globalTypeof := fun n => (binding n).bind hostTypeof

end CoreJS.BrowserWindowRealm
