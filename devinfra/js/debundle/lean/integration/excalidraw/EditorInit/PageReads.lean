import EditorInit.Deployment
import EsmSplit.CoreJS.HostPromise
import EsmSplit.CoreJS.ECMAScriptRealm
import EsmSplit.CoreJS.BrowserWindowRealm

/-! Stable bindings and property reads in the pinned editor's startup realm.
A missing entry leaves the read to another part of the page model. -/

open CoreJS

namespace EditorInit

def promises : List HostPromise := [.standardGlobals, .importMetaAbsent "env"]

/-- The pinned page selects these reusable assumptions in addition to its HTML,
deployment inputs, and application globals. -/
def startupRealm := ECMAScriptRealm.observations.orElse BrowserWindowRealm.observations

private def embeddingRead (deployment : Deployment) : HostRef → Option HostValue
  | .importMeta "env" | .property "window" "EXCALIDRAW_EXPORT_SOURCE" | .property "window" "event" => some .undef
  | .binding "top" | .property "window" "top" => some (.identity "window")
  | .binding "devicePixelRatio" | .property "window" "devicePixelRatio" => some (.number 0x3ff0000000000000)
  | .property "navigator" "clipboard" => do
    guard (← deployment.clipboard).available
    return .identity "clipboard"
  | .property "root" "nodeType" => some (.number 0x3ff0000000000000)
  | .property "root" "ownerDocument" => some (.identity "document")
  | .property "root" key => do
    guard (["addEventListener", "removeEventListener"].contains key)
    return .identity s!"EventTarget.prototype.{key}"
  | _ => none

def pageRead (deployment : Deployment) (ref : HostRef) : Option HostValue :=
  (startupRealm.read ref).orElse fun _ => embeddingRead deployment ref

/-- A page that preserves these reads throughout startup satisfies the two
host promises used to check the editor placement. -/
theorem promises_of_pageReads {world : World} {deployment : Deployment}
    (stable : ∀ {ref value}, pageRead deployment ref = some value → world.StableRead ref value) :
    HostPromise.Worlds promises world := by
  intro p hp
  simp only [promises, List.mem_cons, List.not_mem_nil, or_false] at hp
  rcases hp with rfl | rfl
  · apply ECMAScriptRealm.standardGlobals
    intro ref value h
    apply stable
    simp [pageRead, startupRealm, RealmObservations.orElse, h]
  · exact stable (by rfl)

end EditorInit
