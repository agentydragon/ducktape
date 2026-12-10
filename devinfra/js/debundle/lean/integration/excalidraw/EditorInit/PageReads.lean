module

public import EditorInit.Deployment
public import EsmSplit.CoreJS.HostPromise

public section

/-! Stable bindings and property reads in the pinned editor's startup realm.
A missing entry leaves the read to another part of the page model. -/

open CoreJS

namespace EditorInit

def promises : List HostPromise :=
  [HostPromise.ecmascript, .importMetaAbsent "env", HostPromise.windowStartup,
    HostPromise.typeofRequireUndefined, HostPromise.typeofUndefined "DO_NOT_EXPORT_CRC",
    HostPromise.typeofUndefined "Buffer"]

def startupFacts := HostPromise.premisesFor promises

/-- Apply the selected Window observations and the editor's host promises to the underlying world. -/
@[expose] def startupWorld (window : WindowEnvironment) (base : World) : World :=
  startupFacts.specialize (window.specialize base)

def embeddingRead : HostRef → Option HostValue
  | .property "window" "EXCALIDRAW_EXPORT_SOURCE" => some .undef
  | .property "root" "nodeType" => some (.number 0x3ff0000000000000)
  | .property "root" "ownerDocument" => some (.identity "document")
  | .property "root" key => do
    guard (["addEventListener", "removeEventListener"].contains key)
    return .identity s!"EventTarget.prototype.{key}"
  | .binding name | .property "window" name =>
    (NativeErrorKind.all.find? (·.name == name)).map fun k => .identity k.identity
  | _ => none

end EditorInit

end
