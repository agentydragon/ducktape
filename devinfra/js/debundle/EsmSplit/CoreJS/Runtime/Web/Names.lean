module

@[expose] public section

namespace CoreJS.WebName

/-! Web IDL interface objects and global operations use the public interface
or operation name. Methods installed on a prototype use
`Interface.prototype.operation`. Host-owned instances have separate allocation
identities. These are stable encodings, shared by property and call dispatch. -/

@[match_pattern] abbrev abortController : String := "AbortController"
@[match_pattern] abbrev requestAnimationFrame : String := "requestAnimationFrame"
@[match_pattern] abbrev queueMicrotask : String := "queueMicrotask"
@[match_pattern] abbrev messageChannel : String := "MessageChannel"
@[match_pattern] abbrev documentGetElementById : String := "Document.prototype.getElementById"
@[match_pattern] abbrev documentCreateElement : String := "Document.prototype.createElement"
@[match_pattern] abbrev eventTargetAdd : String := "EventTarget.prototype.addEventListener"
@[match_pattern] abbrev eventTargetRemove : String := "EventTarget.prototype.removeEventListener"
@[match_pattern] abbrev elementReplaceChildren : String := "Element.prototype.replaceChildren"
@[match_pattern] abbrev performanceNow : String := "Performance.prototype.now"
@[match_pattern] abbrev canvasGetContext : String := "HTMLCanvasElement.prototype.getContext"

def eventTargetMember : String → Option String
  | "addEventListener" => some eventTargetAdd
  | "removeEventListener" => some eventTargetRemove
  | _ => none

end CoreJS.WebName

namespace CoreJS.DOM

/-- Only the host boundary uses the string encoding. Decoding classifies a
receiver; the owning state must additionally witness its allocation. -/
inductive Family where
  | element | style | canvas | context | image | text | abortController
  deriving BEq

def Family.stem : Family → String
  | .element => "dom.element."
  | .style => "dom.style."
  | .canvas => "dom.canvas."
  | .context => "dom.context2d."
  | .image => "dom.img."
  | .text => "dom.textNode."
  | .abortController => "dom.abortController."

def Family.name (family : Family) (id : Nat) : String := family.stem ++ toString id

def Family.index? (family : Family) (owner : String) : Option Nat := do
  let suffix ← owner.dropPrefix? family.stem
  let id ← suffix.toString.toNat?
  guard (family.name id == owner)
  return id

def Family.allocated? (family : Family) (owner : String) (count : Nat) : Option Nat := do
  let id ← family.index? owner
  guard (id < count)
  return id

end CoreJS.DOM

end
