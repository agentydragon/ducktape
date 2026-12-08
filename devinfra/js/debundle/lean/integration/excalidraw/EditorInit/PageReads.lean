import EditorInit.Deployment
import EsmSplit.CoreJS.HostPromise
import EsmSplit.CoreJS.TypedArrays

/-! Stable bindings and property reads in the pinned editor's startup realm.
A missing entry leaves the read to another part of the page model. -/

open CoreJS

namespace EditorInit

def promises : List HostPromise := [.standardGlobals, .importMetaAbsent "env"]

private def memberReads : List (String × List String) :=
  [("intrinsic.Object", ["assign", "create", "defineProperty", "is", "getOwnPropertyDescriptor",
      "getOwnPropertyNames", "getPrototypeOf", "setPrototypeOf", "keys", "values", "prototype"]),
   ("intrinsic.Array", ["isArray", "prototype"])]

private def pageBinding : String → Option String
  | "window" | "self" | "globalThis" => some "window"
  | "document" => some "document"
  | "location" => some "location"
  | "top" => some "window"
  | "navigator" => some "navigator"
  | "performance" => some "performance"
  | "Date" => some "Date"
  | "Math" => some "Math"
  | "Symbol" => some "intrinsic.Symbol"
  | "Object" => some "intrinsic.Object"
  | "Array" => some "intrinsic.Array"
  | "RegExp" => some "intrinsic.RegExp"
  | "Error" => some "%Error%"
  | "DOMException" => some "%DOMException%"
  | "Promise" => some "%Promise%"
  | "AbortController" => some "AbortController"
  | "requestAnimationFrame" => some "requestAnimationFrame"
  | name => if (IntegerViewKind.ofName? name).isSome then some s!"intrinsic.{name}"
    else if ["String", "Number", "Proxy", "reportError", "parseInt", "encodeURIComponent", "setTimeout", "clearTimeout", "queueMicrotask", "MessageChannel"].contains name then some name
    else (CollectionKind.all.find? (fun k => k.global == name)).map CollectionKind.identity

def pageRead (deployment : Deployment) (r : HostRef) : Option HostValue := do
    match r with
    | .importMeta "env" => return .undef
    | .binding "devicePixelRatio" | .property "window" "devicePixelRatio" => return .number 0x3ff0000000000000
    | .property "Symbol" "replace" => return .identity "Symbol.replace"
    | .property "Symbol" "split" => return .identity "Symbol.split"
    | .property "Symbol" "isConcatSpreadable" => return .identity "Symbol.isConcatSpreadable"
    | .property "intrinsic.Symbol" "for" => return .identity "intrinsic.Symbol.for"
    | .property "Date" "now" => return .identity "Date.now"
    | .property "Math" "LN2" => return .number 0x3fe62e42fefa39ef
    | .property "Math" "PI" => return .number 0x400921fb54442d18
    | .property "Math" "clz32" => return .identity "Math.clz32"
    | .property "document" "getElementById" => return .identity "Document.prototype.getElementById"
    | .property "root" "nodeType" => return .number 0x3ff0000000000000
    | .property "document" "nodeType" => return .number 0x4022000000000000
    | .property "String.fromCharCode" "apply" | .property "intrinsic.Object.assign" "apply" =>
      return .identity "Function.prototype.apply"
    | .property "window" "event" => return .undef
    | .property "window" "EXCALIDRAW_EXPORT_SOURCE" => return .undef
    | .property "navigator" "clipboard" =>
      guard (← deployment.clipboard).available
      return .identity "clipboard"
    | .binding "HTMLCanvasElement" => return .identity "HTMLCanvasElement"
    | .property "HTMLCanvasElement" "prototype" => return .identity "HTMLCanvasElement.prototype"
    | .property "performance" "now" => return .identity "Performance.prototype.now"
    | .property "window" "top" => return .identity "window"
    | .property "root" "ownerDocument" => return .identity "document"
    | .binding n => return .identity (← pageBinding n)
    | .property owner key =>
      if owner == "window" && ((IntegerViewKind.ofName? key).isSome || ["window","self","globalThis","document","location","navigator","Object","queueMicrotask","Promise","Error","DOMException","AbortController","requestAnimationFrame"].contains key) then
        return .identity (← pageBinding key)
      if ["window","root","document"].contains owner && ["addEventListener","removeEventListener"].contains key then
        return .identity s!"EventTarget.prototype.{key}"
      if owner == "Object.prototype.hasOwnProperty" && key == "call" then
        return .identity "Function.prototype.call"
      guard (((memberReads.lookup owner).getD []).contains key)
      return .identity s!"{owner}.{key}"
    | .importMeta _ => none

/-- A page that preserves these reads throughout startup satisfies the two
host promises used to check the editor placement. -/
theorem promises_of_pageReads {world : World} {deployment : Deployment}
    (stable : ∀ {ref value}, pageRead deployment ref = some value → world.StableRead ref value) :
    HostPromise.Worlds promises world := by
  intro p hp
  simp only [promises, List.mem_cons, List.not_mem_nil, or_false] at hp
  rcases hp with rfl | rfl
  · refine ⟨⟨stable (by rfl), fun _ => stable (by rfl)⟩, ⟨stable (by rfl), fun _ => stable (by rfl)⟩, ?_⟩
    intro k _
    cases k <;> exact stable (by rfl)
  · exact stable (by rfl)

end EditorInit
