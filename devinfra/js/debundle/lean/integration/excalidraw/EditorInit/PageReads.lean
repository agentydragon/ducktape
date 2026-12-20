module

public import EsmSplit.CoreJS.Host.HostPromise
public import EsmSplit.CoreJS.Runtime.Web.Window.Environment

public section

/-! Stable bindings and property reads in the pinned editor's startup realm.
A missing entry leaves the read to another part of the page model. -/

open CoreJS

namespace EditorInit

/-- The Chromium fixture checks these observations before importing the entry. -/
def editorWindow : WindowEnvironment :=
  { topWindow := some "window", devicePixelRatioBits := some 0x3ff0000000000000, outsideEvent := true }

def promises : List HostPromise :=
  [HostPromise.ecmascript, .importMetaAbsent "env", HostPromise.windowStartup,
    HostPromise.typeofRequireUndefined, HostPromise.typeofUndefined "DO_NOT_EXPORT_CRC",
    HostPromise.typeofUndefined "Buffer"]

def startupFacts := HostPromise.premisesFor promises

/-- Apply the selected Window observations and the editor's host promises to the underlying world. -/
@[expose] def startupWorld (window : WindowEnvironment) (base : World) : World :=
  startupFacts.specialize (window.specialize base)

end EditorInit

end
