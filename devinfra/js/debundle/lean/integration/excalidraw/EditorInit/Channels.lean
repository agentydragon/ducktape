import EsmSplit.CoreJS.Value

open CoreJS

namespace EditorInit.Channels

structure Port where
  handler : Option Nat := none
  enabled : Bool := false

/-- Two consecutive ports belong to each channel. Setting `onmessage` enables
the port and retains the canonical handler. During the pinned synchronous
startup no message is posted or delivered. Posting and dispatch stay outside
this fragment. -/
structure State where
  ports : Array Port := #[]

def count (state : State) : Nat := state.ports.size / 2

def started (state : State) : Nat := (state.ports.filter (·.enabled)).size

private def channelPrefix := "MessageChannel instance "
private def portPrefix := "MessagePort instance "

private def index? (stem name : String) : Option Nat :=
  (name.dropPrefix? stem).bind (·.toString.toNat?)

def identity? (name : String) : Option HostObjectIdentity := do
  guard ((index? channelPrefix name).isSome || (index? portPrefix name).isSome)
  return {identity := name}

def create (state : State) : Request × State :=
  (.done (.host s!"{channelPrefix}{count state}"), {ports := (state.ports.push {}).push {}})

def portRef (state : State) (owner key : String) : Option HostValue := do
  let channel ← index? channelPrefix owner
  let offset ← match key with
    | "port1" => some 0
    | "port2" => some 1
    | _ => none
  let index := 2 * channel + offset
  guard (index < state.ports.size)
  return .identity s!"{portPrefix}{index}"

def getHandler (state : State) (owner key : String) : Option WVal := do
  guard (key == "onmessage")
  let port ← state.ports[(← index? portPrefix owner)]?
  return (port.handler.map WVal.handle).getD (.prim .null)

def setHandler (state : State) (owner key : String) (handler : Option Nat) : Option (HostResult × State) := do
  guard (key == "onmessage")
  let index ← index? portPrefix owner
  guard (index < state.ports.size)
  return (.ret .undef, {ports := state.ports.set! index {handler, enabled := true}})

end EditorInit.Channels
