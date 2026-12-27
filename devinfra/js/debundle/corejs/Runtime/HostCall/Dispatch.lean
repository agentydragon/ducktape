module

public import CoreJS.State.World
public import CoreJS.Value.IntrinsicName

@[expose] public section

namespace CoreJS.HostDispatch

/-- A host step can finish immediately or ask the evaluator a question. A frame
belongs to the handler that made the request, even if evaluation reenters the
host and starts a different builtin before the reply comes back. -/
structure Next (State Frame : Type) where
  request : Request
  state : State
  pending : Option Frame := none

def Next.map (next : Next S F) (state : S → T) (frame : F → G) : Next T G :=
  ⟨next.request, state next.state, next.pending.map frame⟩

def Next.withFrame (state : S) (request : Request) (frame : F) : Next S F :=
  match request with
  | .done _ | .throw _ | .unknown _ | .resource _ => ⟨request, state, none⟩
  | _ => ⟨request, state, some frame⟩

def continueWith (tag : P → F) (state : S) (next : Request × Option P) : Next S F :=
  ⟨next.1, state, next.2.map tag⟩

/-- [Call](https://tc39.es/ecma262/#sec-call) supplies the resolved thisArgument.
For an unanswered call, distinguish an object handle from a host
identity recognized by the realm.
Never inspect a program object or render argument values. -/
def missingCall (receiverName? : HostIdentity → Option String) (name : HostIdentity) (receiver : WVal) : String :=
  let reason := s!"unimplemented host function {name}"
  match receiver with
  | .host id =>
    match receiverName? id with
    | some known => s!"{reason} (receiver {known})"
    | none => reason
  | .handle _ =>
    if name == IntrinsicName.functionPrototypeToString then s!"{reason} (receiver object handle)"
    else reason
  | _ => reason

/-- Start a nested host call without consuming the caller's frame. A reply
resumes only the top frame; its next request replaces that frame. -/
def talk (receiverName? : HostIdentity → Option String)
    (start : Told → S → Option (Next S F)) (resume : F → Told → S → Next S F)
    (getFrames : S → List F) (setFrames : S → List F → S) (message : Told) (state : S) :
    Request × S :=
  let frames := getFrames state
  let reply (next : Next S F) (rest : List F) :=
    (next.request, setFrames next.state (next.pending.toList ++ rest))
  match message with
  | .host name receiver _ construct =>
    if let some next := start message state then reply next frames
    else (.unknown (if construct then s!"unimplemented host constructor {name}"
      else missingCall receiverName? name receiver), state)
  | .run .. => (.unknown "opaque code", state)
  | other =>
    match frames with
    | frame :: rest => reply (resume frame other state) rest
    | [] => (.unknown "unexpected host response", state)

end CoreJS.HostDispatch

end
