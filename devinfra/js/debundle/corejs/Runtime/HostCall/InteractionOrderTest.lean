module

import CoreJS.Machine.Basic

public section

open CoreJS

private inductive HostEvent where
  | read (ref : HostRef)
  | call (name : HostIdentity) (this : Primitive) (args : List Primitive)
  | enter
  | write (value : Primitive)
  | objectWrite (handle : Nat) (callable : Bool)
  | threw (value : Primitive)
  deriving DecidableEq

private def hostEventWorld : World where
  σ := List HostEvent
  init := []
  step := fun name this args events =>
    if name == IntrinsicName.mathRandom then
      (.ret (.num 0.5), events ++ [.call name this args])
    else
      (.unknown s!"unexpected host function {name}", events)
  talk := fun _ events => (.unknown "unexpected opaque code", events)
  hostRef := fun
    | .property (.embedder "window") "innerWidth", events =>
      let ref := HostRef.property (.embedder "window") "innerWidth"
      some (.number 0x3ff0000000000000, events ++ [.read ref])
    | .property IntrinsicName.math "random", events =>
      let ref := HostRef.property IntrinsicName.math "random"
      some (.identity IntrinsicName.mathRandom, events ++ [.read ref])
    | _, _ => none

private def mathRandom : Expr :=
  .callMethod (.host IntrinsicName.math) (.str "random") []

private def interactionStmts : List Stmt :=
  [.expr (.get (.host (.embedder "window")) (.str "innerWidth")), .expr mathRandom, .throw (.str "after host call")]

private def expectedEvents : List HostEvent :=
  [.read (.property (.embedder "window") "innerWidth"),
    .read (.property IntrinsicName.math "random"),
    .call IntrinsicName.mathRandom .undef []]

private def preservesInteractionOrder : Bool :=
  match Machine.runProgram hostEventWorld [] 20 (.single interactionStmts) with
  | .throw value s =>
    decide (value = .str "after host call") &&
      decide ((show List HostEvent from s.world.state) = expectedEvents)
  | _ => false

/-- Reenter through the handed function, then propagate the callback's throw.
The host write uses the callback receiver. The intervening primitive call
must see that write and its own state must survive the throw. -/
private def reentrant (forge : Bool) : World where
  σ := List HostEvent
  init := []
  step := fun name this args events =>
    if name == IntrinsicName.mathRandom && events.contains (.write (.str "first")) then
      hostEventWorld.step name this args events
    else
      (.unknown "resumed callback did not observe the preceding host write", events)
  hostRef := hostEventWorld.hostRef
  talk := fun
    | .host (.embedder "invoke") (.prim .undef) [.handle k] false, events =>
      let target := if forge then k + 1 else k
      (.call (.handle target) (.host (.embedder "sink")) [.prim (.str "first"), .prim (.str "last")], events ++ [.enter])
    | .threw (.prim reason), events => (.throw (.prim reason), events ++ [.threw reason])
    | _, events => (.unknown "unexpected callback result", events)
  hostSet := fun
    | .embedder "sink", "seen", .prim value, events => some (.ret .undef, events ++ [.write value])
    | _, _, _, _ => none

private def checkReentry : IO Unit := do
  let callback := Expr.func (.mk (.fixed "callback") .normal false ["a", "b"] [
    .expr (.assign (.member .this (.str "seen")) (.var "a")),
    .expr mathRandom,
    .throw (.var "b")])
  let run (forge : Bool) := Machine.runProgram (reentrant forge) [] 100 (.single [
    .expr (.call (.host (.embedder "invoke")) [callback])])
  match run false with
  | .throw (.str "last") s =>
    let expected : List HostEvent := [.enter, .write (.str "first"),
      .read (.property IntrinsicName.math "random"), .call IntrinsicName.mathRandom .undef [],
      .threw (.str "last")]
    unless (show List HostEvent from s.world.state) == expected do
      throw (IO.userError "callback lost its receiver, argument order or effects")
  | .unknown why _ => throw (IO.userError s!"callback stopped: {why.message}")
  | .throw _ _ => throw (IO.userError "callback threw a different value")
  | .ok _ _ => throw (IO.userError "callback returned instead of propagating its throw")
  | .fuel => throw (IO.userError "callback exhausted machine fuel")
  | .violated promise => throw (IO.userError s!"callback violated {promise}")
  match run true with
  | .unknown (.model "the world names an object it was not handed") s =>
    unless (show List HostEvent from s.world.state) == [.enter] && s.world.handed.size == 1 do
      throw (IO.userError "a forged callback ran or erased the host's entry effect")
  | _ => throw (IO.userError "the host called a function it was never handed")

/-- Object writes reuse the canonical handed handle. A thrown write reply
keeps its successor state, while an unanswered write remains unknown. -/
private def checkHostWrites : IO Unit := do
  let sink := HostIdentity.embedder "sink"
  let accepted : World := {
    σ := List HostEvent
    init := []
    step := hostEventWorld.step
    talk := hostEventWorld.talk
    hostSet := fun
      | .embedder "sink", _, .handle handle callable, events =>
        some (.ret .undef, events ++ [.objectWrite handle callable])
      | _, _, _, _ => none
  }
  let objectWrites := Machine.runProgram accepted [] 40 (.single [
    .decl .const "value" (.obj []),
    .expr (.assign (.member (.host sink) (.str "first")) (.var "value")),
    .expr (.assign (.member (.host sink) (.str "second")) (.var "value")),
  ])
  match objectWrites with
  | .ok _ s =>
    unless s.world.handed.size == 1 &&
        (show List HostEvent from s.world.state) == [.objectWrite 0 false, .objectWrite 0 false] do
      throw (IO.userError "the same object did not reuse its handed host handle")
  | _ => throw (IO.userError "a successful host object write did not complete")

  let throwing : World := {
    accepted with
    hostSet := fun _ _ value events =>
      match value with
      | .prim primitive => some (.throw (.str "write refused"), events ++ [.write primitive])
      | _ => none
  }
  match Machine.runProgram throwing [] 20 (.single [
    .expr (.assign (.member (.host sink) (.str "value")) (.str "attempted")),
  ]) with
  | .throw (.str "write refused") s =>
    unless (show List HostEvent from s.world.state) == [.write (.str "attempted")] do
      throw (IO.userError "the thrown write reply lost its world successor state")
  | _ => throw (IO.userError "a thrown host write reply did not propagate")

  let unanswered : World := { accepted with hostSet := fun _ _ _ _ => none }
  match Machine.runProgram unanswered [] 20 (.single [
    .expr (.assign (.member (.host sink) (.str "value")) (.str "attempted")),
  ]) with
  | .unknown (.model reason) s =>
    unless reason == "a property of host value sink is written" && s.world.state.isEmpty do
      throw (IO.userError "an unanswered write became successful or changed host state")
  | _ => throw (IO.userError "an unanswered host write was accepted")

/-- The same intrinsic answers a primitive locally but must hand an opaque
argument to the host, along with the original receiver and extra arguments. -/
private def checkFallback : IO Unit := do
  let world : World := {
    σ := List HostEvent
    init := []
    step := hostEventWorld.step
    talk := fun
      | .host Array.isArrayHandle (.host (.embedder "receiver")) [.host (.embedder "opaque"), .prim (.str "extra")] false, events =>
        (.done (.prim (.bool true)), events ++ [.enter])
      | _, events => (.unknown "unexpected conversation", events) }
  let invoke (v : Val) : M world Val :=
    Machine.call 12 (.host Array.isArrayHandle) (.host (.embedder "receiver")) [v, .str "extra"]
  let .ok (.bool false) s := invoke .null (initialState world 0 [])
    | throw (IO.userError "expected a local array test")
  let .ok (.bool true) t := invoke (.host (.embedder "opaque")) s
    | throw (IO.userError "expected the host to answer for its object")
  unless (show List HostEvent from t.world.state) == [.enter] do
    throw (IO.userError "expected exactly one conversation")

/-- A host handle can print exactly like an intrinsic. It must not acquire
the intrinsic's classification, local call or typed-array metadata access. -/
private def checkIdentity : IO Unit := do
  let impostor := HostIdentity.embedder (toString Array.isArrayHandle)
  let world : World := {
    World.probe with
    talk := fun
      | .host (.embedder "%Array.isArray%") _ [.prim .null] false, s => (.done (.prim (.bool true)), s)
      | _, s => (.unknown "unexpected conversation", s) }
  let call (id : HostIdentity) := Machine.call (W := world) 12 (.host id) .undef [.null]
  let .ok (.bool false) s := call Array.isArrayHandle (initialState world 0 [])
    | throw (IO.userError "intrinsic array test did not run locally")
  let .ok (.bool true) _ := call impostor s
    | throw (IO.userError "embedder handle selected the intrinsic")
  unless (intrinsicType? impostor).isNone && !isIntrinsicFunction impostor &&
      (integerViewGetterKey? (.embedder "get %TypedArray.prototype.length%")).isNone &&
      (integerViewGetterKey? (.intrinsic (.unlisted "get %TypedArray.prototype.lengthExtra%"))).isNone do
    throw (IO.userError "classification depended on the handle spelling")

/-- A reference saved through a live realm lookup keeps the original code
after the property is replaced by an embedder function with the same spelling. -/
private def checkRealmReplacement : IO Unit := do
  let world : World := {
    World.probe with
    hostRef := fun
      | .binding "original", s => some (.identity IntrinsicName.functionPrototypeToString, s)
      | _, _ => none
    talk := fun
      | .host IntrinsicName.functionPrototypeToString _ [] false, s => (.done (.prim (.str "native")), s)
      | .host (.embedder "%Function.prototype.toString%") _ [] false, s => (.done (.prim (.str "replacement")), s)
      | _, s => (.unknown "unexpected conversation", s) }
  let run : M world (List Val) := do
    let call := Machine.call (W := world) 32
    let base := Val.obj functionProto
    let key := Val.str "toString"
    let saved ← getProp call base key
    let alias ← readObservedRef (.binding "original")
    setProp call base key (.host (.embedder "%Function.prototype.toString%"))
    let fresh ← getProp call base key
    return [saved, alias, ← call saved base [], ← call fresh base []]
  let .ok values _ := run (initialState world 0 [])
    | throw (IO.userError "realm lookup, replacement or invocation stopped")
  unless values == [.obj functionToString, .obj functionToString, .str "native", .str "replacement"] do
    throw (IO.userError "saved and replaced realm methods lost their identities")

def main : IO Unit := do
  checkRealmReplacement
  checkIdentity
  checkFallback
  checkReentry
  checkHostWrites
  unless preservesInteractionOrder do
    throw (IO.userError "the evaluator did not preserve property, host-call, and throw order")

end
