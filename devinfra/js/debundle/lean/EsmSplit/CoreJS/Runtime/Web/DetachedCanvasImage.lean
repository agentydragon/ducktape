module

public import EsmSplit.CoreJS.Runtime

@[expose] public section

/-! A browser capability for detached canvases and images. A world selecting this
model provides a 2D context with the filter property and supports SVG data URLs.
This module owns the identities and state changes for `createElement("canvas")`,
`getContext("2d")`, `createElement("img")`, and the observed `src` assignment. -/

open CoreJS

namespace CoreJS.DetachedCanvasImage

structure State where
  canvases : Nat := 0
  contexts : Array Nat := #[]
  images : Array (Option String) := #[]

def canvasName (id : Nat) : String := s!"dom.canvas.{id}"
def contextName (id : Nat) : String := s!"dom.context2d.{id}"
def imageName (id : Nat) : String := s!"dom.img.{id}"

def hostFunction (name : String) : Bool :=
  ["Document.prototype.createElement", "HTMLCanvasElement.prototype.getContext"].contains name

def hostObject (name : String) : Option HostObjectIdentity :=
  if hostFunction name || name.startsWith "dom.canvas." ||
      name.startsWith "dom.context2d." || name.startsWith "dom.img." then
    some { identity := name }
  else none

def hostTypeof (name : String) : Option String :=
  if hostFunction name then some "function"
  else if (hostObject name).isSome then some "object"
  else none

def read (state : State) : HostRef → Option HostValue
  | .property "document" "createElement" => some (.identity "Document.prototype.createElement")
  | .property owner "getContext" => do
    guard ((List.range state.canvases).any (fun id => owner == canvasName id))
    some (.identity "HTMLCanvasElement.prototype.getContext")
  | _ => none

def canObserveIn (owner : String) : Bool := owner.startsWith "dom.context2d."

def inProperty (state : State) (owner key : String) : Option Bool :=
  if key == "filter" && state.contexts.any (fun id => owner == contextName id) then some true
  else none

/-- Accept the observed string assignment only on an image allocated by this page. -/
def write (state : State) (owner key : String) (value : Primitive) : Option (HostResult × State) := do
  guard (key == "src")
  let id ← (List.range state.images.size).find? (fun i => owner == imageName i)
  let .str js := value | none
  let text ← js.toString?
  guard (text.startsWith "data:image/svg+xml,")
  return (.ret .undef, {state with images := state.images.set! id (some text)})

def talk (message : Told) (state : State) : Option (Request × State) :=
  match message with
  | .host "Document.prototype.createElement" (.host "document") [.prim (.str tag)] false =>
    if tag == "canvas" then
      some (.done (.host (canvasName state.canvases)), {state with canvases := state.canvases + 1})
    else if tag == "img" then
      some (.done (.host (imageName state.images.size)), {state with images := state.images.push none})
    else some (.unknown "document.createElement requests another tag", state)
  | .host "HTMLCanvasElement.prototype.getContext" (.host owner) [.prim (.str "2d")] false => do
    let id ← (List.range state.canvases).find? (fun id => owner == canvasName id)
    some (.done (.host (contextName id)), {state with contexts := state.contexts.push id})
  | .host "Document.prototype.createElement" _ _ _ =>
    some (.unknown "document.createElement requires a supported tag on the document", state)
  | _ => none

end CoreJS.DetachedCanvasImage

end
