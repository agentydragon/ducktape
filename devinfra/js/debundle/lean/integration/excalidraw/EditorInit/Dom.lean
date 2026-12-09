module

public import EsmSplit.CoreJS.Runtime.Web.DetachedCanvasImage
public import EsmSplit.CoreJS.Runtime.Web.TextNodes
public import EsmSplit.CoreJS.Runtime

public section

/-! The DOM observations used by the pinned editor's synchronous startup.
Each `createElement("div")` allocates a distinct element and style identity.
Only the measured capability and CSS style property keys are answered. -/

open CoreJS

namespace EditorInit.Dom

structure State where
  /-- Each div and its style share an allocation index. -/
  divCount : Nat := 0
  canvasImage : DetachedCanvasImage.State := {}
  textNodes : TextNodes.State := {}
  abortControllers : Nat := 0

def elementName (id : Nat) : String := s!"dom.element.{id}"
def styleName (id : Nat) : String := s!"dom.style.{id}"

def isNode (state : State) (name : String) : Bool :=
  name == "document" ||
    (List.range state.divCount).any (fun id => name == elementName id) ||
    (List.range state.canvasImage.canvases).any (fun id => name == DetachedCanvasImage.canvasName id) ||
    (List.range state.canvasImage.images.size).any (fun id => name == DetachedCanvasImage.imageName id) ||
    (state.textNodes.nodeIndex name).isSome

private def hostFunction (name : String) : Bool :=
  ["Element", "Element.prototype.replaceChildren",
    "AnimationEvent", "TransitionEvent"].contains name

def hostObject (name : String) : Option HostObjectIdentity :=
  if hostFunction name || name == "Element.prototype" || name.startsWith "dom.abortController." || name.startsWith "dom.element." || name.startsWith "dom.style." then
    some { identity := name }
  else (DetachedCanvasImage.hostObject name).orElse fun _ => TextNodes.hostObject name

def hostTypeof (name : String) : Option String :=
  if hostFunction name then some "function"
  else (DetachedCanvasImage.hostTypeof name).orElse fun _ =>
    (TextNodes.hostTypeof name).orElse fun _ =>
    if (hostObject name).isSome then some "object" else none

def globalTypeof (name : String) : Option String :=
  if ["Element", "AnimationEvent", "TransitionEvent"].contains name then some "function" else none

def read (state : State) (ref : HostRef) : Option HostValue :=
  (DetachedCanvasImage.read state.canvasImage ref).orElse fun _ =>
    (TextNodes.ref ref).orElse fun _ =>
    match ref with
    | .binding "Element" | .property "window" "Element" => some (.identity "Element")
    | .property "Element" "prototype" => some (.identity "Element.prototype")
    | .property "Element.prototype" "replaceChildren" => some (.identity "Element.prototype.replaceChildren")
    | .property "document" "documentMode" => some .undef
    | .binding "AnimationEvent" | .property "window" "AnimationEvent" =>
      some (.identity "AnimationEvent")
    | .binding "TransitionEvent" | .property "window" "TransitionEvent" =>
      some (.identity "TransitionEvent")
    | .property owner "style" => do
      let id ← (List.range state.divCount).find? (fun id => owner == elementName id)
      some (.identity (styleName id))
    | _ => none

/-- A `false` is an observed absence, not a fallback for an unrecognized key. -/
def inProperty (state : State) (owner key : String) : Option Bool :=
  if owner == "window" then
    if ["AnimationEvent", "TransitionEvent", "CompositionEvent", "TextEvent"].contains key then some true
    else if key == "netscape" then some false
    else none
  else if owner == "document" then
    if key == "oninput" then some true
    else if ["ontouchend", "documentMode"].contains key then some false
    else none
  else if (List.range state.divCount).any (fun id => owner == styleName id) then
    match key with
    | "animation" | "WebkitAnimation" | "transition" | "WebkitTransition" => some true
    | "MozAnimation" | "MozTransition" => some false
    | _ => none
  else DetachedCanvasImage.inProperty state.canvasImage owner key

/-- Classification can name an allocated style before its ID is known to CoreJS;
`inProperty` still rejects unallocated identities. -/
def canObserveIn (owner : String) : Bool :=
  owner == "window" || owner == "document" || owner.startsWith "dom.style." ||
    DetachedCanvasImage.canObserveIn owner

def readValue (state : State) (owner key : String) : Option WVal :=
  TextNodes.read state.textNodes owner key

def write (state : State) (owner key : String) (value : Primitive) : Option (HostResult × State) :=
  ((DetachedCanvasImage.write state.canvasImage owner key value).map fun (result, canvasImage) =>
    (result, {state with canvasImage})).orElse fun _ =>
    (TextNodes.write state.textNodes owner key value).map fun (result, textNodes) =>
      (result, {state with textNodes})

def talk (message : Told) (state : State) : Option (Request × State) :=
  match message with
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

end EditorInit.Dom

end
