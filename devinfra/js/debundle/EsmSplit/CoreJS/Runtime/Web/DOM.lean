module

public import EsmSplit.CoreJS.Runtime.Web.Names
public import EsmSplit.CoreJS.Runtime.Web.Contract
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

/-- Interface exposure gives Has, Get, Resolve and typeof together. A
document probe is an initial observation: an expando can supersede it. -/
def Features.contract (features : Features) : WindowContract :=
  let names := features.window.filterMap fun (key, member) =>
    if member == .interfaceObject then some key else none
  { stable := {
      typeofBindings := HostPremises.types .function names
      typeofIdentities := HostPremises.types .function names
      refs := names.flatMap fun name =>
        [(.binding name, .identity name), (.property "window" name, .identity name)] }
    probes :=
      (features.window.map fun (key, member) =>
        ⟨"window", key, member != .presence false, s!"dom.windowInterfaces: {key}"⟩) ++
      (features.document.map fun (key, present) =>
        ⟨"document", key, present, s!"dom.documentPresence.{key}"⟩) }

/-- Compile once per world. Allocation checks below use live state. -/
structure Model where
  stable : HostPremises
  probes : Std.HashMap (String × String) WindowProbe
  inlineStyle : List (String × Bool)
  nativeReplaceChildren : Bool

def Features.compile (features : Features) : Model :=
  let c := features.contract
  ⟨c.stable, c.index, features.inlineStyle, features.nativeReplaceChildren⟩

def hasInterface (model : Model) (name : String) : Bool :=
  model.stable.typeofIdentities.lookup name == some .function

structure State where
  /-- Each div and its style share an allocation index. -/
  divCount : Nat := 0
  canvasImage : DetachedCanvasImage.State := {}
  textNodes : TextNodes.State := {}
  abortControllers : Nat := 0

def elementName (id : Nat) : String := Family.element.name id
def styleName (id : Nat) : String := Family.style.name id

/-- Nodes allocated by this document, which an observer keeps reachable. -/
def isNode (state : State) (name : String) : Bool :=
  name == "document" ||
    (Family.element.allocated? name state.divCount).isSome ||
    (Family.canvas.allocated? name state.canvasImage.canvases).isSome ||
    (Family.image.allocated? name state.canvasImage.images.size).isSome ||
    (state.textNodes.nodeIndex name).isSome

/-- Names the deployment exposes as callable DOM members. -/
def hostFunction (model : Model) (name : String) : Bool :=
  hasInterface model name ||
    (model.nativeReplaceChildren && name == WebName.elementReplaceChildren)

def hostObject (model : Model) (name : String) : Option HostObjectIdentity :=
  if hostFunction model name || (hasInterface model "Element" && name == "Element.prototype") ||
      (Family.abortController.index? name).isSome || (Family.element.index? name).isSome || (Family.style.index? name).isSome then
    some { identity := name }
  else (DetachedCanvasImage.hostObject name).orElse fun _ => TextNodes.hostObject name

def hostTypeof (model : Model) (name : String) : Option String :=
  if hostFunction model name then some "function"
  else (DetachedCanvasImage.hostTypeof name).orElse fun _ =>
    (TextNodes.hostTypeof name).orElse fun _ =>
    if (hostObject model name).isSome then some "object" else none

def globalTypeof (model : Model) (name : String) : Option String := do
  return (← model.stable.typeofBindings.lookup name).text

def read (model : Model) (state : State) (ref : HostRef) : Option HostValue :=
  (DetachedCanvasImage.read state.canvasImage ref).orElse fun _ =>
    (TextNodes.ref ref).orElse fun _ =>
      match ref with
      | .binding _ | .property "window" _ => model.stable.refs.lookup ref
      | .property "Element" "prototype" => do
        guard (hasInterface model "Element")
        return .identity "Element.prototype"
      | .property "Element.prototype" "replaceChildren" => do
        guard model.nativeReplaceChildren
        return .identity WebName.elementReplaceChildren
      | .property "document" key => do
        guard ((model.probes[("document", key)]?).any (fun p => !p.present))
        return .undef
      | .property owner "style" => do
        let id ← Family.element.allocated? owner state.divCount
        return .identity (styleName id)
      | _ => none

/-- A `false` is an observed absence, not a fallback for an unrecognized key. -/
def inProperty (model : Model) (state : State) (owner key : String) : Option Bool :=
  if owner == "window" || owner == "document" then
    (model.probes[(owner, key)]?).map (·.present)
  else if (Family.style.allocated? owner state.divCount).isSome then model.inlineStyle.lookup key
  else DetachedCanvasImage.inProperty state.canvasImage owner key

/-- Classification can name an allocated style before its ID is known to CoreJS;
`inProperty` still rejects unallocated identities. -/
def canObserveIn (owner : String) : Bool :=
  owner == "window" || owner == "document" || (Family.style.index? owner).isSome ||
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
  | .host WebName.abortController (.host WebName.abortController) [] true =>
    some (.done (.host (Family.abortController.name state.abortControllers)),
      {state with abortControllers := state.abortControllers + 1})
  | .host WebName.documentCreateElement (.host "document") [.prim (.str tag)] false =>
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
