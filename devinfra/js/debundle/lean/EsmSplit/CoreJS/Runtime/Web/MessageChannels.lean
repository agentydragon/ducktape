module

public import EsmSplit.CoreJS.Runtime.Web.Names
public import EsmSplit.CoreJS.Runtime

@[expose] public section

/-! MessageChannel construction and MessagePort handler state for synchronous
startup. Posting, delivery, transfer, and explicit start and close calls stay
at the opaque host boundary. -/

namespace CoreJS.MessageChannels

structure Port where
  handler : Option Nat := none
  enabled : Bool := false

/-- Each channel owns two consecutive ports. An `onmessage` assignment enables
the port, including an initial assignment of `null`. An installed handler is a
canonical CoreJS handle, retained until it is replaced or cleared. -/
structure State where
  ports : Array Port := #[]

def count (state : State) : Nat := state.ports.size / 2

def started (state : State) : Nat := (state.ports.filter (·.enabled)).size

def channelPrefix := "MessageChannel instance "
def portPrefix := "MessagePort instance "

def index? (stem name : String) : Option Nat := do
  let index ← (← name.dropPrefix? stem).toString.toNat?
  guard (name == s!"{stem}{index}")
  return index

def identity? (name : String) : Option HostObjectIdentity := do
  guard ((index? channelPrefix name).isSome || (index? portPrefix name).isSome)
  return { identity := name }

def talk (message : Told) (state : State) : Option (Request × State) :=
  match message with
  | .host WebName.messageChannel (.host WebName.messageChannel) [] true =>
    some (.done (.host s!"{channelPrefix}{count state}"), { ports := (state.ports.push {}).push {} })
  | _ => none

def portRef (state : State) (owner key : String) : Option HostValue := do
  let channel ← index? channelPrefix owner
  let offset ← match key with
    | "port1" => some 0
    | "port2" => some 1
    | _ => none
  let index := 2 * channel + offset
  guard (index < state.ports.size)
  return .identity s!"{portPrefix}{index}"

def onmessagePort (state : State) (owner key : String) : Option (Nat × Port) := do
  guard (key == "onmessage")
  let index ← index? portPrefix owner
  let port ← state.ports[index]?
  return (index, port)

def getHandler (state : State) (owner key : String) : Option WVal := do
  let (_, port) ← onmessagePort state owner key
  return (port.handler.map WVal.handle).getD (.prim .null)

def assignHandler (state : State) (index : Nat) (handler : Option Nat) : HostResult × State :=
  (.ret .undef, { ports := state.ports.set! index { handler, enabled := true } })

def setPrimitive (state : State) (owner key : String) (value : Primitive) : Option (HostResult × State) := do
  let (index, _) ← onmessagePort state owner key
  match value with
  | .null => return assignHandler state index none
  | _ => return (.unknown "MessagePort.onmessage primitive assignment requires null", state)

def setHandle (state : State) (owner key : String) (handle : Nat) (callable : Bool) : Option (HostResult × State) := do
  let (index, _) ← onmessagePort state owner key
  if callable then
    return assignHandler state index (some handle)
  else
    return (.unknown "MessagePort.onmessage needs a callable object", state)

end CoreJS.MessageChannels

end
