module

public import EsmSplit.CoreJS.Runtime
public import Lean.Data.Json

public section

open CoreJS

namespace EditorInit

structure Registration where
  target : String
  type : String
  deriving Lean.ToJson

inductive CallbackIdentity where
  | handle (id : Nat)
  | bound (identity : String)
  deriving DecidableEq, BEq

structure Listener extends Registration where
  callback : Option CallbackIdentity
  capture : Bool := false
  once : Bool := false
  passive : Option Bool := none

/-- Argument shape recorded by the browser wrapper without reading option properties. -/
structure ListenerArguments where
  listenerKind : String
  option : Lean.Json
  deriving Lean.ToJson

structure Events where
  calls : Array Registration := #[]
  removals : Array Registration := #[]
  arguments : Array ListenerArguments := #[]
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
and capture (DOM §2.7). The call trace also records passive feature probes. -/
private def finish (remove : Bool) (listener : Listener) (events : Events) : EventStep × Events := Id.run do
  let done := EventStep.finish (.done (.prim .undef))
  if listener.callback.isNone then return (done, events)
  let matchesListener := fun (other : Listener) =>
    listener.target == other.target && listener.type == other.type &&
    listener.capture == other.capture && listener.callback == other.callback
  if remove then return (done, {events with installed := events.installed.filter (!matchesListener ·)})
  if events.installed.any matchesListener then return (done, events)
  let passive := listener.passive.getD (["window","document"].contains listener.target &&
    ["touchstart","touchmove","wheel","mousewheel"].contains listener.type)
  return (done, {events with installed := {listener with passive := some passive} :: events.installed})

/-- Read each Web IDL dictionary member exactly once, base dictionary first,
then derived members in lexicographic order. Getters can reenter the page. -/
private def next (remove : Bool) (options : WVal) (listener : Listener) (events : Events) :
    List String → EventStep × Events
  | [] => finish remove listener events
  | key :: remaining => (.read ⟨remove, options, listener, key, remaining⟩, events)

private def truth : WVal → Option Bool
  | .prim .undef | .prim .null => some false
  | .prim (.bool b) => some b
  | .prim (.str s) => some (!s.isEmpty)
  | .prim (.num x) => some (!(x == 0 || x.isNaN))
  | .handle _ | .error .. | .wellKnownSymbol _ => some true
  | .host _ => none

def OptionsRead.resume (r : OptionsRead) (value : WVal) (events : Events) : EventStep × Events := Id.run do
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
  | "passive" => return continue_ {r.listener with passive := some b}
  | _ => return fail "unknown listener option"

def listenerCall (boundIdentities : List String) (remove : Bool) (receiver : WVal)
    (args : List WVal) (events : Events) : EventStep × Events := Id.run do
  let fail := fun reason => (EventStep.finish (.unknown reason), events)
  let .host target := receiver | return fail "unknown EventTarget receiver"
  unless ["window","document","root"].contains target do return fail "unknown EventTarget receiver"
  let .prim (.str name) :: cb :: rest := args | return fail "unsupported listener arguments"
  let some name := name.toString? | return fail "ill-formed event type"
  let callback ← match cb with
    | .handle n => pure (some (.handle n))
    | .host identity =>
      if boundIdentities.contains identity then pure (some (.bound identity))
      else return fail "unsupported event listener callback"
    | .prim .null | .prim .undef => pure none
    | _ => return fail "unsupported event listener callback"
  let listener : Listener := {target, type := name, callback}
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

end EditorInit

end
