module

public import EditorInit.Deployment
public import EsmSplit.CoreJS.Runtime

public section

/-! The own React markers observed on the root element and document at the
synchronous return from the pinned editor entry. -/

open CoreJS

namespace EditorInit.ReactRoot

structure State where
  /-- The fiber object assigned to the root by React.createRoot. -/
  rootContainer : Option (Nat × Bool) := none
  /-- Plain data properties installed by React's event listener setup. -/
  rootListening : Option Primitive := none
  documentListening : Option Primitive := none

/-- React derives this key from its first Math.random sample. Use the exact
Number.toString(36) spelling captured by the browser deployment. -/
def reactContainerKey (deployment : Deployment) : Option String := do
  let draw ← deployment.random[0]?
  return "__reactContainer$" ++ (draw.radix36.drop 2).toString

/-- React derives this key from its second Math.random sample. -/
def reactListeningKey (deployment : Deployment) : Option String := do
  let draw ← deployment.random[1]?
  return "_reactListening" ++ (draw.radix36.drop 2).toString

/-- Read only the measured container and listener expandos. An absent value on
a recognized key reads as `undefined`; an unrecognized owner or key is refused. -/
def getExpando (deployment : Deployment) (state : State) (owner key : String) : Option WVal := do
  if owner == "root" && some key == reactContainerKey deployment then
    return (state.rootContainer.map fun (handle, _) => WVal.handle handle).getD (.prim .undef)
  if some key == reactListeningKey deployment then
    if owner == "root" then return .prim (state.rootListening.getD .undef)
    if owner == "document" then return .prim (state.documentListening.getD .undef)
  none

/-- Store primitive listener flags only under the measured root/document key. -/
def setExpandoPrimitive (deployment : Deployment) (state : State) (owner key : String)
    (value : Primitive) : Option (HostResult × State) := do
  guard (some key == reactListeningKey deployment)
  if owner == "root" then return (.ret .undef, {state with rootListening := some value})
  if owner == "document" then return (.ret .undef, {state with documentListening := some value})
  none

/-- Store React's root container handle only under its measured key. -/
def setExpandoHandle (deployment : Deployment) (state : State) (owner key : String)
    (handle : Nat) (callable : Bool) : Option (HostResult × State) := do
  guard (owner == "root" && some key == reactContainerKey deployment)
  return (.ret .undef, {state with rootContainer := some (handle, callable)})

end EditorInit.ReactRoot

end
