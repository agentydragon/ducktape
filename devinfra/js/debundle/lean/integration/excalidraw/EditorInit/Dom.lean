import EsmSplit.CoreJS.Value

/-! The DOM observations used by the pinned editor's synchronous startup.
Each `createElement("div")` allocates a distinct element and style identity.
Only the measured capability and CSS style property keys are answered. -/

open CoreJS

namespace EditorInit.Dom

structure State where
  /-- IDs of elements allocated by this page world. Their paired styles use the same IDs. -/
  elements : List Nat := []

def elementName (id : Nat) : String := s!"dom.element.{id}"
def styleName (id : Nat) : String := s!"dom.style.{id}"

def hostObject (name : String) : Option HostObjectIdentity :=
  if name.startsWith "dom.element." || name.startsWith "dom.style." then
    some { identity := name }
  else none

def hostTypeof (name : String) : Option String :=
  if name == "Document.prototype.createElement" ||
      ["AnimationEvent", "TransitionEvent"].contains name then some "function"
  else if (hostObject name).isSome then some "object"
  else none

def globalTypeof (name : String) : Option String :=
  if ["AnimationEvent", "TransitionEvent"].contains name then some "function" else none

def read (state : State) : HostRef → Option HostValue
  | .property "document" "createElement" => some (.identity "Document.prototype.createElement")
  | .binding "AnimationEvent" | .property "window" "AnimationEvent" =>
    some (.identity "AnimationEvent")
  | .binding "TransitionEvent" | .property "window" "TransitionEvent" =>
    some (.identity "TransitionEvent")
  | .property owner "style" => do
    let id ← state.elements.find? (fun id => owner == elementName id)
    some (.identity (styleName id))
  | _ => none

/-- A `false` is an observed absence, not a fallback for an unrecognized key. -/
def inProperty (state : State) (owner key : String) : Option Bool :=
  if owner == "window" then
    if ["AnimationEvent", "TransitionEvent"].contains key then some true
    else if key == "netscape" then some false
    else none
  else if owner == "document" then
    if key == "ontouchend" then some false else none
  else if state.elements.any (fun id => owner == styleName id) then
    match key with
    | "animation" | "WebkitAnimation" | "transition" | "WebkitTransition" => some true
    | "MozAnimation" | "MozTransition" => some false
    | _ => none
  else none

/-- Classification can name an allocated style before its ID is known to CoreJS;
`inProperty` still rejects identities absent from `State.elements`. -/
def canObserveIn (owner : String) : Bool :=
  owner == "window" || owner == "document" || owner.startsWith "dom.style."

def talk (message : Told) (state : State) : Option (Request × State) :=
  match message with
  | .host "Document.prototype.createElement" (.host "document") [.prim (.str tag)] false =>
    if tag == "div" then
      let id := state.elements.length
      some (.done (.host (elementName id)), { state with elements := id :: state.elements })
    else some (.unknown "document.createElement requests another tag", state)
  | .host "Document.prototype.createElement" _ _ _ =>
    some (.unknown "document.createElement requires a div on the document", state)
  | _ => none

end EditorInit.Dom
