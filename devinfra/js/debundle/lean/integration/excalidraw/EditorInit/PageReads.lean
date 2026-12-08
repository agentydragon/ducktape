import EditorInit.Deployment
import EsmSplit.CoreJS.HostPromise

/-! Stable bindings and property reads in the pinned editor's startup realm.
A missing entry leaves the read to another part of the page model. -/

open CoreJS

namespace EditorInit

def promises : List HostPromise :=
  [HostPromise.ecmascript, .importMetaAbsent "env", HostPromise.windowStartup]

def startupFacts := HostPromise.premisesFor promises

def embeddingRead (deployment : Deployment) : HostRef → Option HostValue
  | .property "window" "EXCALIDRAW_EXPORT_SOURCE" | .property "window" "event" => some .undef
  | .binding "top" | .property "window" "top" => some (.identity "window")
  | .binding "devicePixelRatio" | .property "window" "devicePixelRatio" => some (.number 0x3ff0000000000000)
  | .property "navigator" "clipboard" => do
    guard (← deployment.clipboard).available
    return .identity "clipboard"
  | .property "root" "nodeType" => some (.number 0x3ff0000000000000)
  | .property "root" "ownerDocument" => some (.identity "document")
  | .property "%Object%" "setPrototypeOf" => some (.identity "%Object.setPrototypeOf%")
  | .property IntrinsicName.math key => do
    guard (["floor", "log", "max", "min", "random", "round"].contains key)
    return .identity (IntrinsicIdentity.staticMethod "Math" key).handle
  | .property "String" "fromCharCode" => some (.identity "%String.fromCharCode%")
  | .property "root" key => do
    guard (["addEventListener", "removeEventListener"].contains key)
    return .identity s!"EventTarget.prototype.{key}"
  | .binding name | .property "window" name =>
    (NativeErrorKind.all.find? (·.name == name)).map fun k => .identity k.identity
  | _ => none

def pageRead (deployment : Deployment) (ref : HostRef) : Option HostValue :=
  (startupFacts.refs.lookup ref).orElse fun _ => embeddingRead deployment ref

end EditorInit
