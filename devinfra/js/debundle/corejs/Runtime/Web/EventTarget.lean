module

public import CoreJS.Runtime.Dispatch
public import Lean.Data.Json

@[expose] public section

/-! DOM EventTarget listener registration and removal during synchronous execution.
The embedding identifies its EventTargets and their roles in the document tree.
[EventTarget](https://dom.spec.whatwg.org/#interface-eventtarget) ·
[Default passive value](https://dom.spec.whatwg.org/#default-passive-value) -/

namespace CoreJS.EventTarget

inductive TargetKind where
  | window | document | documentElement | body | other
  deriving BEq

def TargetKind.defaultPassiveValue (kind : TargetKind) (type : String) : Bool :=
  kind != .other && ["touchstart", "touchmove", "wheel", "mousewheel"].contains type

structure Registration where
  target : String
  type : String
  deriving Lean.ToJson

inductive CallbackIdentity where
  | handle (id : Nat)
  | bound (identity : HostIdentity)
  deriving DecidableEq, BEq

structure Listener extends Registration where
  callback : Option CallbackIdentity
  capture : Bool := false
  once : Bool := false
  passive : Bool := false

structure State where
  calls : Array Registration := #[]
  removals : Array Registration := #[]
  installed : List Listener := []

structure OptionsRead where
  remove : Bool
  options : WVal
  listener : Listener
  member : String
  remaining : List String

inductive EventStep where
  | finish (request : Request)
  | read (next : OptionsRead)

/-- No event is dispatched during this synchronous module evaluation. Listeners
keep their callback handles. Removal and duplicate detection use type, callback,
and capture (DOM §2.7). A listener without a callback is recorded as a call
but installs nothing, matching the wrapper trace. -/
def finish (remove : Bool) (listener : Listener) (events : State) : EventStep × State := Id.run do
  let done := EventStep.finish (.done (.prim .undef))
  if listener.callback.isNone then return (done, events)
  let matchesListener := fun (other : Listener) =>
    listener.target == other.target && listener.type == other.type &&
    listener.capture == other.capture && listener.callback == other.callback
  if remove then return (done, {events with installed := events.installed.filter (!matchesListener ·)})
  if events.installed.any matchesListener then return (done, events)
  return (done, {events with installed := listener :: events.installed})

/-- Read each Web IDL dictionary member exactly once, base dictionary first,
then derived members in lexicographic order. Getters can reenter the page. -/
def next (remove : Bool) (options : WVal) (listener : Listener) (events : State) :
    List String → EventStep × State
  | [] => finish remove listener events
  | key :: remaining => (.read ⟨remove, options, listener, key, remaining⟩, events)

def truth : WVal → Option Bool
  | .prim .undef | .prim .null => some false
  | .prim (.bool b) => some b
  | .prim (.str s) => some (!s.isEmpty)
  | .prim (.bigint n) => some (n != 0)
  | .prim (.num x) => some (!(x == 0 || x.isNaN))
  | .handle _ | .error .. | .wellKnownSymbol _ => some true
  | .host _ => none

def OptionsRead.resume (r : OptionsRead) (value : WVal) (events : State) : EventStep × State := Id.run do
  let fail := fun reason => (EventStep.finish (.unknown reason), events)
  let continue_ := fun listener => next r.remove r.options listener events r.remaining
  if r.member == "signal" then
    if value matches .prim .undef then return continue_ r.listener
    return fail "listener with an AbortSignal"
  if r.member == "passive" && (value matches .prim .undef) then return continue_ r.listener
  let some b := truth value | return fail "unsupported listener option conversion"
  match r.member with
  | "capture" => return continue_ {r.listener with capture := b}
  | "once" => return continue_ {r.listener with once := b}
  | "passive" => return continue_ {r.listener with passive := b}
  | _ => return fail "unknown listener option"

/-- An unrecognized receiver has no modeled EventTarget operations. The embedding
supplies the roles of the supported receivers for this synchronous registration. -/
def listenerCall (classify : String → Option TargetKind) (boundIdentities : List HostIdentity) (remove : Bool) (receiver : WVal)
    (args : List WVal) (events : State) : EventStep × State := Id.run do
  let fail := fun reason => (EventStep.finish (.unknown reason), events)
  let .host (.embedder target) := receiver | return fail "unknown EventTarget receiver"
  let some kind := classify target | return fail "unknown EventTarget receiver"
  let .prim (.str name) :: cb :: rest := args | return fail "unsupported listener arguments"
  let some name := name.toString? | return fail "ill-formed event type"
  let callback ← match cb with
    | .handle n => pure (some (.handle n))
    | .host identity =>
      if boundIdentities.contains identity then pure (some (.bound identity))
      else return fail "unsupported event listener callback"
    | .prim .null | .prim .undef => pure none
    | _ => return fail "unsupported event listener callback"
  let listener : Listener := {target, type := name, callback, passive := kind.defaultPassiveValue name}
  let events := if remove then {events with removals := events.removals.push listener.toRegistration}
    else {events with calls := events.calls.push listener.toRegistration}
  let options := rest.headD (.prim .undef)
  match options with
  | .handle _ => return next remove options listener events (if remove then ["capture"] else ["capture","once","passive","signal"])
  | .prim .undef | .prim .null => return finish remove listener events
  | .error .. => return fail "unsupported Error-object listener options"
  | _ =>
    let some b := truth options | return fail "unsupported listener options"
    return finish remove {listener with capture := b} events

end CoreJS.EventTarget

end
