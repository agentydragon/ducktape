module

import CoreJS.Runtime.Web.EventTarget

public section

open CoreJS.EventTarget
open CoreJS

private def targetKind : String → Option TargetKind
  | "page" => some .window
  | "doc" => some .document
  | "html" => some .documentElement
  | "body" => some .body
  | "element" => some .other
  | _ => none

private def completed : EventStep → Bool
  | .finish (.done (.prim .undef)) => true
  | _ => false

private def unknown : EventStep → Bool
  | .finish (.unknown _) => true
  | _ => false

private def check (condition : Bool) (message : String) : IO Unit := do
  unless condition do
    throw (IO.userError message)

private def checkOptionsReadOrder : IO Unit := do
  let (first, initial) := listenerCall targetKind [] false (.host (.embedder "element"))
    [.prim (.str "wheel"), .handle 7, .handle 10] {}
  let some call := initial.calls[0]? | throw (IO.userError "listener call was not recorded")
  check (initial.calls.size == 1 && call.target == "element" && call.type == "wheel")
    "listener call did not retain its target and type"

  let expected : List (String × WVal) := [
    ("capture", .prim (.bool true)),
    ("once", .prim (.bool false)),
    ("passive", .prim (.bool true)),
    ("signal", .prim .undef),
  ]
  let mut step := first
  let mut events := initial
  for (member, value) in expected do
    let .read options := step | throw (IO.userError s!"expected an options read for {member}")
    check (options.member == member) s!"expected options getter {member}, got {options.member}"
    let (nextStep, nextEvents) := options.resume value events
    step := nextStep
    events := nextEvents

  check (completed step) "listener option reads did not finish normally"
  match events.installed with
  | [listener] =>
    check (listener.capture && !listener.once && listener.passive)
      "listener option values were not applied"
  | _ => throw (IO.userError "expected one listener after applying options")

private def checkDuplicateAndRemoval : IO Unit := do
  let receiver := .host (.embedder "element")
  let callback := .handle 4
  let noCapture := [.prim (.str "click"), callback]
  let withCapture := noCapture ++ [.prim (.bool true)]

  let (added, one) := listenerCall targetKind [] false receiver noCapture {}
  check (completed added && one.installed.length == 1) "first listener registration failed"
  let (duplicate, stillOne) := listenerCall targetKind [] false receiver noCapture one
  check (completed duplicate && stillOne.installed.length == 1 && stillOne.calls.size == 2)
    "duplicate registration was installed twice or omitted from the call trace"

  let (capturing, both) := listenerCall targetKind [] false receiver withCapture stillOne
  check (completed capturing && both.installed.length == 2)
    "capture changed the listener identity used for registration"
  check (both.installed.any (·.capture) && both.installed.any (fun listener => !listener.capture))
    "both capture variants were not retained"

  let (removed, remaining) := listenerCall targetKind [] true receiver noCapture both
  check (completed removed && remaining.removals.size == 1 && remaining.installed.length == 1)
    "removing capture=false did not remove exactly one listener"
  check (remaining.installed.all (·.capture))
    "capture=false removal also removed the capture=true listener"

private def checkDefaultPassiveValue : IO Unit := do
  for (target, type, expected) in [
      ("page", "touchstart", true), ("doc", "touchmove", true), ("html", "wheel", true),
      ("body", "mousewheel", true), ("element", "wheel", false), ("doc", "click", false)] do
    let (step, state) := listenerCall targetKind [] false (.host (.embedder target)) [.prim (.str type), .handle 1] {}
    check (completed step && state.installed.head?.map (·.passive) == some expected)
      s!"wrong default passive value for {target}/{type}"

private def checkInvalidInputs : IO Unit := do
  let args := [.prim (.str "click"), .handle 9]
  let (badReceiver, untouched) := listenerCall targetKind [] false (.host (.embedder "button")) args {}
  check (unknown badReceiver && untouched.calls.isEmpty && untouched.installed.isEmpty)
    "unsupported EventTarget receiver changed listener state"

  let (badArguments, _) := listenerCall targetKind [] false (.host (.embedder "element")) [.prim (.num 1), .handle 9] {}
  check (unknown badArguments) "non-string event type was accepted"

  let (badCallback, _) := listenerCall targetKind [] false (.host (.embedder "element"))
    [.prim (.str "click"), .host (.embedder "unbound-callback")] {}
  check (unknown badCallback) "unbound listener callback was accepted"

  let boundIdentity := HostIdentity.boundFunction 0
  let (boundCallback, boundEvents) := listenerCall targetKind [boundIdentity] false (.host (.embedder "element"))
    [.prim (.str "click"), .host boundIdentity] {}
  check (completed boundCallback && boundEvents.installed.any
      (fun listener => listener.callback == some (.bound boundIdentity)))
    "caller-provided bound listener identity was not retained"

  let (nullCallback, noListener) := listenerCall targetKind [] false (.host (.embedder "element"))
    [.prim (.str "load"), .prim .null] {}
  check (completed nullCallback && noListener.calls.size == 1 && noListener.installed.isEmpty)
    "null callback caller behavior changed"

  let (badOptions, observed) := listenerCall targetKind [] false (.host (.embedder "element"))
    [.prim (.str "click"), .handle 9, .host (.embedder "unsupported-options")] {}
  check (unknown badOptions && observed.calls.isEmpty && observed.installed.isEmpty)
    "unsupported options were accepted or changed listener state"

  let (symbolOptions, symbolObserved) := listenerCall targetKind [] false (.host (.embedder "element"))
    [.prim (.str "click"), .handle 9, .wellKnownSymbol .iterator] {}
  check (completed symbolOptions && symbolObserved.installed.any (fun listener => listener.capture))
    "a well-known symbol options value did not convert to capture=true"

  let (errorOptions, errorObserved) := listenerCall targetKind [] false (.host (.embedder "element"))
    [.prim (.str "click"), .handle 9, .error .type "options"] {}
  check (unknown errorOptions && errorObserved.calls.isEmpty && errorObserved.installed.isEmpty)
    "Error-object options were coerced to capture=true instead of stopping"

private def checkAbortSignalRefusal : IO Unit := do
  let (first, initial) := listenerCall targetKind [] false (.host (.embedder "element"))
    [.prim (.str "wheel"), .handle 7, .handle 10] {}
  let .read capture := first | throw (IO.userError "expected capture option read")
  let (second, afterCapture) := capture.resume (.prim (.bool false)) initial
  let .read once := second | throw (IO.userError "expected once option read")
  let (third, afterOnce) := once.resume (.prim (.bool false)) afterCapture
  let .read passive := third | throw (IO.userError "expected passive option read")
  let (fourth, afterPassive) := passive.resume (.prim (.bool false)) afterOnce
  let .read signal := fourth | throw (IO.userError "expected signal option read")
  let (last, events) := signal.resume (.handle 99) afterPassive
  check (unknown last && events.installed.isEmpty)
    "non-undefined AbortSignal should refuse registration"

def main : IO Unit := do
  checkOptionsReadOrder
  checkDuplicateAndRemoval
  checkDefaultPassiveValue
  checkInvalidInputs
  checkAbortSignalRefusal

end
