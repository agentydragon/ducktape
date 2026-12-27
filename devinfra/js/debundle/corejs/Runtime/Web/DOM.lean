module

public import CoreJS.Runtime.Web.Names
public import CoreJS.Runtime.Dispatch
public import CoreJS.Runtime.Web.DetachedCanvasImage
public import CoreJS.Runtime.Web.TextNodes

@[expose] public section

/-! An opt-in model of [Document.createElement](https://dom.spec.whatwg.org/#dom-document-createelement),
[inline style objects](https://drafts.csswg.org/cssom/#dom-elementcssinlinestyle-style), and
[AbortController construction](https://dom.spec.whatwg.org/#dom-abortcontroller-abortcontroller).
Each `createElement("div")` allocates a distinct element and style identity. The deployment supplies
the observed Window, Document, and inline-style members, so a probe for a member that deployment did
not observe stays unanswered. -/

namespace CoreJS.DOM

/-- A presence observation alone does not identify a Window property's value.
An interface observation supplies the unreplaced Web IDL interface object through
both the ambient binding and the Window property.
[Web IDL interface objects](https://webidl.spec.whatwg.org/#interface-object) -/
inductive WindowMember where
  | presence (present : Bool)
  | interfaceObject
  deriving BEq

structure Features where
  /-- Window members observed by `in`, or resolved to their interface object. -/
  window : List (String × WindowMember) := []
  /-- Document members observed by `in`. -/
  document : List (String × Bool) := []
  /-- CSS properties observed on an inline style object. -/
  inlineStyle : List (String × Bool) := []
  /-- The observed `Element.prototype.replaceChildren` method. -/
  nativeReplaceChildren : Bool := false

/-- Whether the deployment resolved this Window name to its interface object. -/
def hasInterface (features : Features) (name : String) : Bool :=
  features.window.lookup name == some .interfaceObject

structure State where
  /-- Each div and its style share an allocation index. -/
  divCount : Nat := 0
  canvasImage : DetachedCanvasImage.State := {}
  textNodes : TextNodes.State := {}
  abortControllers : Nat := 0

def elementName (id : Nat) : String := s!"dom.element.{id}"
def styleName (id : Nat) : String := s!"dom.style.{id}"

/-- Nodes allocated by this document, which an observer keeps reachable. -/
def isNode (state : State) (name : String) : Bool :=
  name == "document" ||
    (List.range state.divCount).any (fun id => name == elementName id) ||
    (List.range state.canvasImage.canvases).any (fun id => name == DetachedCanvasImage.canvasName id) ||
    (List.range state.canvasImage.images.size).any (fun id => name == DetachedCanvasImage.imageName id) ||
    (state.textNodes.nodeIndex name).isSome

/-- Names the deployment exposes as callable DOM members. -/
def hostFunction (features : Features) (name : String) : Bool :=
  hasInterface features name ||
    (features.nativeReplaceChildren && name == WebName.elementReplaceChildren)

def hostObject (features : Features) (name : String) : Option HostObjectIdentity :=
  if hostFunction features name || (hasInterface features "Element" && name == "Element.prototype") ||
      name.startsWith "dom.abortController." || name.startsWith "dom.element." || name.startsWith "dom.style." then
    some { identity := .embedder name }
  else (DetachedCanvasImage.hostObject name).orElse fun _ => TextNodes.hostObject name

def hostTypeof (features : Features) (name : String) : Option String :=
  if hostFunction features name then some "function"
  else (DetachedCanvasImage.hostTypeof name).orElse fun _ =>
    (TextNodes.hostTypeof name).orElse fun _ =>
    if (hostObject features name).isSome then some "object" else none

def globalTypeof (features : Features) (name : String) : Option String := do
  guard (hasInterface features name)
  return "function"

def read (features : Features) (state : State) (ref : HostRef) : Option HostValue :=
  (DetachedCanvasImage.read state.canvasImage ref).orElse fun _ =>
    (TextNodes.ref ref).orElse fun _ =>
      match ref with
      | .binding key | .property (.embedder "window") key => do
        guard (hasInterface features key)
        return .identity (.embedder key)
      | .property (.embedder "Element") "prototype" => do
        guard (hasInterface features "Element")
        return .identity (.embedder "Element.prototype")
      | .property (.embedder "Element.prototype") "replaceChildren" => do
        guard features.nativeReplaceChildren
        return .identity (.embedder WebName.elementReplaceChildren)
      | .property (.embedder "document") key => do
        guard (features.document.lookup key == some false)
        return .undef
      | .property (.embedder owner) "style" => do
        let id ← (List.range state.divCount).find? (fun id => owner == elementName id)
        return .identity (.embedder (styleName id))
      | _ => none

/-- A `false` is an observed absence, not a fallback for an unrecognized key. -/
def inProperty (features : Features) (state : State) (owner key : String) : Option Bool :=
  if owner == "window" then (features.window.lookup key).map fun
    | .presence present => present
    | .interfaceObject => true
  else if owner == "document" then features.document.lookup key
  else if (List.range state.divCount).any (fun id => owner == styleName id) then features.inlineStyle.lookup key
  else DetachedCanvasImage.inProperty state.canvasImage owner key

/-- Classification can name an allocated style before its ID is known to CoreJS;
`inProperty` still rejects unallocated identities. -/
def canObserveIn (owner : String) : Bool :=
  owner == "window" || owner == "document" || owner.startsWith "dom.style." ||
    DetachedCanvasImage.canObserveIn owner

/-- The observed data of a text node allocated by this document. -/
def readValue (state : State) (owner key : String) : Option WVal :=
  TextNodes.read state.textNodes owner key

/-- The pinned detached images receive data URLs before returning from the entry.
The stored string is the content attribute as observed by getAttribute. -/
def write (state : State) (owner key : String) (value : Primitive) : Option (HostResult × State) :=
  ((DetachedCanvasImage.write state.canvasImage owner key value).map fun (result, canvasImage) =>
    (result, {state with canvasImage})).orElse fun _ =>
    (TextNodes.write state.textNodes owner key value).map fun (result, textNodes) =>
      (result, {state with textNodes})

def talk (message : Told) (state : State) : Option (Request × State) :=
  match message with
  | .host (.embedder WebName.abortController) (.host (.embedder WebName.abortController)) [] true =>
    some (.done (.host (.embedder s!"dom.abortController.{state.abortControllers}")),
      {state with abortControllers := state.abortControllers + 1})
  | .host (.embedder WebName.documentCreateElement) (.host (.embedder "document")) [.prim (.str tag)] false =>
    if tag == "div" then
      some (.done (.host (.embedder (elementName state.divCount))), {state with divCount := state.divCount + 1})
    else canvasImage
  | _ =>
    canvasImage.orElse fun _ =>
      (TextNodes.talk message state.textNodes).map fun (request, textNodes) =>
        (request, {state with textNodes})
where
  canvasImage := (DetachedCanvasImage.talk message state.canvasImage).map fun (request, next) =>
    (request, {state with canvasImage := next})

end CoreJS.DOM

end
