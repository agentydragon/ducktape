module

public import CoreJS.Runtime.Dispatch

@[expose] public section

/-! Detached text nodes created by a document with a string argument. Their
identity and UTF-16 data belong to the host. Primitive data assignments use
DOMString conversion. -/

namespace CoreJS.TextNodes

structure State where
  data : Array JSString := #[]

def createIdentity : String := "Document.prototype.createTextNode"

def nodeName (id : Nat) : String := s!"dom.textNode.{id}"

def hostObject (name : String) : Option HostObjectIdentity :=
  if name == createIdentity || name.startsWith "dom.textNode." then some {identity := .embedder name}
  else none

def hostTypeof (name : String) : Option String :=
  if name == createIdentity then some "function"
  else (hostObject name).map fun _ => "object"

def ref : HostRef → Option HostValue
  | .property (.embedder "document") "createTextNode" => some (.identity (.embedder createIdentity))
  | _ => none

def State.nodeIndex (state : State) (owner : String) : Option Nat :=
  (List.range state.data.size).find? (fun id => nodeName id == owner)

def dataIndex (state : State) (owner key : String) : Option Nat := do
  guard (key == "data")
  state.nodeIndex owner

def read (state : State) (owner key : String) : Option WVal := do
  let id ← dataIndex state owner key
  return .prim (.str (← state.data[id]?))

def write (state : State) (owner key : String) (value : Primitive) : Option (HostResult × State) := do
  let id ← dataIndex state owner key
  return match toStr value.val with
  | .ok text => (.ret .undef, {state with data := state.data.set! id text})
  | .error (.error kind message) => (.error kind message, state)
  | .error (.resource bound) => (.resource bound, state)
  | .error (.unknown why) => (.unknown why, state)

def talk (message : Told) (state : State) : Option (Request × State) := do
  let .host (.embedder name) (.host (.embedder "document")) (.prim (.str text) :: _) false := message | none
  guard (name == createIdentity)
  return (.done (.host (.embedder (nodeName state.data.size))), {state with data := state.data.push text})

end CoreJS.TextNodes

end
