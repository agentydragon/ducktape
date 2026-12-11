module

public import EsmSplit.CoreJS.Runtime
public import EsmSplit.CoreJS.Runtime.Web.DetachedCanvasImage
public import EsmSplit.CoreJS.Runtime.Web.TextNodes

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
  /-- IDs whose `Document.getElementById` lookup returns an existing element. -/
  documentElementIds : List String := []
  /-- Keys absent at startup on the object and its prototype chain. -/
  expandoKeys : List (String × List String) := []

/-- Whether the deployment resolved this Window name to its interface object. -/
def hasInterface (features : Features) (name : String) : Bool :=
  features.window.lookup name == some .interfaceObject

def documentElementIdentity (id : String) : String := s!"document.element.{id}"

def Features.isDocumentElement (features : Features) (identity : String) : Bool :=
  features.documentElementIds.any (fun id => documentElementIdentity id == identity)

/-- Properties observed on each element returned by a configured ID lookup. -/
def documentElementProperty : String → Option HostValue
  | "nodeType" => some (.number 0x3ff0000000000000)
  | "ownerDocument" => some (.identity "document")
  | "addEventListener" => some (.identity "EventTarget.prototype.addEventListener")
  | "removeEventListener" => some (.identity "EventTarget.prototype.removeEventListener")
  | _ => none

structure State where
  /-- Each div and its style share an allocation index. -/
  divCount : Nat := 0
  canvasImage : DetachedCanvasImage.State := {}
  textNodes : TextNodes.State := {}
  abortControllers : Nat := 0
  expandoValues : Std.HashMap (String × String) WVal := {}

def Features.allowsExpando (features : Features) (owner key : String) : Bool :=
  (features.expandoKeys.lookup owner).any (·.contains key)

def readExpando (features : Features) (state : State) (owner key : String) : Option WVal := do
  guard (features.allowsExpando owner key)
  return state.expandoValues[(owner, key)]?.getD (.prim .undef)

def hasExpando (features : Features) (state : State) (owner key : String) : Option Bool := do
  guard (features.allowsExpando owner key)
  return state.expandoValues.contains (owner, key)

def writeExpando (features : Features) (state : State) (owner key : String)
    (value : WVal) : Option (HostResult × State) := do
  guard (features.allowsExpando owner key)
  return (.ret .undef, { state with expandoValues := state.expandoValues.insert (owner, key) value })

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
    (features.nativeReplaceChildren && name == "Element.prototype.replaceChildren")

def hostObject (features : Features) (name : String) : Option HostObjectIdentity :=
  if features.isDocumentElement name || hostFunction features name ||
      (hasInterface features "Element" && name == "Element.prototype") ||
      name.startsWith "dom.abortController." || name.startsWith "dom.element." || name.startsWith "dom.style." then
    some { identity := name }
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
      | .binding key | .property "window" key => do
        guard (hasInterface features key)
        return .identity key
      | .property "Element" "prototype" => do
        guard (hasInterface features "Element")
        return .identity "Element.prototype"
      | .property "Element.prototype" "replaceChildren" => do
        guard features.nativeReplaceChildren
        return .identity "Element.prototype.replaceChildren"
      | .property "document" key => do
        guard (features.document.lookup key == some false && !features.allowsExpando "document" key)
        return .undef
      | .property owner "style" => do
        let id ← (List.range state.divCount).find? (fun id => owner == elementName id)
        return .identity (styleName id)
      | .property owner key => do
        guard (features.isDocumentElement owner)
        documentElementProperty key
      | _ => none

/-- A `false` is an observed absence, not a fallback for an unrecognized key. -/
def inProperty (features : Features) (state : State) (owner key : String) : Option Bool :=
  (hasExpando features state owner key).orElse fun _ =>
    if owner == "window" then (features.window.lookup key).map fun
      | .presence present => present
      | .interfaceObject => true
    else if owner == "document" then features.document.lookup key
    else if features.isDocumentElement owner then (documentElementProperty key).map fun _ => true
    else if (List.range state.divCount).any (fun id => owner == styleName id) then features.inlineStyle.lookup key
    else DetachedCanvasImage.inProperty state.canvasImage owner key

/-- Classification can name an allocated style before its ID is known to CoreJS;
`inProperty` still rejects unallocated identities. -/
def canObserveIn (owner : String) (features : Features := {}) : Bool :=
  features.isDocumentElement owner || owner == "window" || owner == "document" || owner.startsWith "dom.style." ||
    DetachedCanvasImage.canObserveIn owner

/-- Values from the document's text nodes and declared expandos. -/
def readValue (state : State) (owner key : String) (features : Features := {}) : Option WVal :=
  (TextNodes.read state.textNodes owner key).orElse fun _ => readExpando features state owner key

/-- The pinned detached images receive data URLs before returning from the entry.
The stored string is the content attribute as observed by getAttribute. -/
def write (state : State) (owner key : String) (value : Primitive) (features : Features := {}) :
    Option (HostResult × State) :=
  ((DetachedCanvasImage.write state.canvasImage owner key value).map fun (result, canvasImage) =>
    (result, {state with canvasImage})).orElse fun _ =>
    ((TextNodes.write state.textNodes owner key value).map fun (result, textNodes) =>
      (result, {state with textNodes})).orElse fun _ =>
        writeExpando features state owner key (.prim value)

def talk (message : Told) (state : State) (features : Features := {}) : Option (Request × State) :=
  match message with
  | .host "Document.prototype.getElementById" (.host "document") (.prim (.str key) :: _) false => do
    guard (!features.documentElementIds.isEmpty)
    match key.toString? with
    | some id =>
      if features.documentElementIds.contains id then
        return (.done (.host (documentElementIdentity id)), state)
      else return (.unknown s!"document.getElementById queries an undeclared element {repr id}", state)
    | none => return (.unknown "document.getElementById requires a well-formed element ID", state)
  | .host "AbortController" (.host "AbortController") [] true =>
    some (.done (.host s!"dom.abortController.{state.abortControllers}"),
      {state with abortControllers := state.abortControllers + 1})
  | .host "Document.prototype.createElement" (.host "document") [.prim (.str tag)] false =>
    if tag == "div" then
      some (.done (.host (elementName state.divCount)), {state with divCount := state.divCount + 1})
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
