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
private def reentrant (forge : Bool) (reply : Option HostResult) : World where
  σ := List HostEvent
  init := []
  step := hostEventWorld.step
  hostRef := hostEventWorld.hostRef
  talk := fun
    | .host (.embedder "invoke") (.prim .undef) [.handle k] false, events =>
      let target := if forge then k + 1 else k
      (.call (.handle target) (.host (.embedder "sink")) [.prim (.str "first"), .prim (.str "last")], events ++ [.enter])
    | .threw (.prim reason), events => (.throw (.prim reason), events ++ [.threw reason])
    | _, events => (.unknown "unexpected callback result", events)
  hostSet := fun
    | .embedder "sink", "seen", .prim value, events => reply.map (·, events ++ [.write value])
    | _, _, _, _ => none

private def checkReentry : IO Unit := do
  let callback := Expr.func (.mk (.fixed "callback") .normal false ["a", "b"] [
    .expr (.assign (.member .this (.str "seen")) (.var "a")),
    .expr mathRandom,
    .throw (.var "b")])
  let run (forge : Bool) (reply : Option HostResult) := Machine.runProgram (reentrant forge reply) [] 100 (.single [
    .expr (.call (.host (.embedder "invoke")) [callback])])
  match run false (some (.ret .undef)) with
  | .throw (.str "last") s =>
    let expected : List HostEvent := [.enter, .write (.str "first"),
      .read (.property IntrinsicName.math "random"), .call IntrinsicName.mathRandom .undef [],
      .threw (.str "last")]
    unless (show List HostEvent from s.world.state) == expected do
      throw (IO.userError "callback lost its receiver, argument order or effects")
  | _ => throw (IO.userError "the host failed to propagate the callback throw")
  match run false (some (.throw (.str "setter"))) with
  | .throw (.str "setter") s =>
    unless (show List HostEvent from s.world.state) ==
        [.enter, .write (.str "first"), .threw (.str "setter")] do
      throw (IO.userError "throwing setter lost its write or ran the rest of the callback")
  | _ => throw (IO.userError "the setter throw did not reach the caller")
  match run false none with
  | .unknown (.model _) s =>
    unless (show List HostEvent from s.world.state) == [.enter] && s.world.handed.size == 1 do
      throw (IO.userError "missing reply rolled back the entry or ran the callback past the write")
  | _ => throw (IO.userError "a missing setter reply was accepted or caught as a callback throw")
  match run true (some (.ret .undef)) with
  | .unknown (.model "the world names an object it was not handed") s =>
    unless (show List HostEvent from s.world.state) == [.enter] && s.world.handed.size == 1 do
      throw (IO.userError "a forged callback ran or erased the host's entry effect")
  | _ => throw (IO.userError "the host called a function it was never handed")

/-- A callback writes a handed object to its host receiver, then throws.
The host catches that callback throw and resumes the outer JavaScript, which
reads the property and compares it with the original object. -/
private def checkObjectReentry : IO Unit := do
  let sink := HostIdentity.embedder "sink"
  let world : World := {
    σ := List HostEvent
    init := []
    step := fun _ _ _ events => (.unknown "unexpected primitive host call", events)
    talk := fun
      | .host (.embedder "invoke") (.prim .undef) [.handle callback, .handle value] false, events =>
        (.call (.handle callback) (.host sink) [.handle value], events ++ [.enter])
      | .threw (.prim (.str "callback failed")), events => (.done (.prim .undef), events)
      | _, events => (.unknown "unexpected callback result", events)
    hostSet := fun
      | .embedder "sink", "seen", .handle handle callable, events =>
        some (.ret .undef, events ++ [.objectWrite handle callable])
      | _, _, _, _ => none
    hostGetValue := fun
      | .embedder "sink", "seen", events => do
        let handle ← events.findSome? fun
          | .objectWrite handle _ => some handle
          | _ => none
        some (.handle handle, events)
      | _, _, _ => none }
  let callback := Expr.func (.mk (.fixed "callback") .normal false ["value"] [
    .expr (.assign (.member .this (.str "seen")) (.var "value")),
    .throw (.str "callback failed")])
  let value := Expr.obj []
  match Machine.runProgram world [] 100 (.single [
      .decl .const "value" value,
      .decl .const "callback" callback,
      .expr (.call (.host (.embedder "invoke")) [.var "callback", .var "value"]),
      .ite (.binary .strictEq (.var "value") (.get (.host sink) (.str "seen")))
        (.block []) (.throw (.str "object identity changed"))]) with
  | .ok _ s =>
    unless (show List HostEvent from s.world.state) == [.enter, .objectWrite 1 false] &&
        s.world.handed.size == 2 do
      throw (IO.userError "object identity or callback write state changed across reentry")
  | _ => throw (IO.userError "resumed JavaScript did not observe the callback's object write")

/-- The setter accepts only the exact receiver, key and handed function.
Missing replies preserve the new slot. A retry reuses that slot, and
the exception carries the setter's state back to the caller. -/
private def checkWriteHandoff : IO Unit := do
  let sink := HostIdentity.embedder "sink"
  let world : World := {
    σ := Bool
    init := false
    step := fun _ _ _ s => (.unknown "unexpected host call", s)
    talk := fun _ s => (.unknown "unexpected conversation", s)
    hostSet := fun
      | .embedder "sink", "callback", .handle 0 true, false => some (.throw (.str "saved"), true)
      | _, _, _, _ => none }
  let build : M world Val := do
    makeFunc ⟨[], .undef, none⟩ (.mk (.fixed "callback") .arrow false [] [])
  let .ok (.obj a) start := build (initialState world 0 [])
    | throw (IO.userError "callback allocation failed")
  let assign owner key := setHostProperty (W := world) owner key (.obj a)
  for (owner, key) in [(sink, "other"), (.embedder "other", "callback")] do
    let .unknown (.model _) sent := assign owner key start
      | throw (IO.userError "a setter for a different receiver or key answered")
    unless !(show Bool from sent.world.state) && sent.world.handed == #[a] do
      throw (IO.userError "unanswered write changed private state or lost the callback")
    let .throw (.str "saved") after := assign sink "callback" sent
      | throw (IO.userError "the setter did not receive the original callable handle")
    unless (show Bool from after.world.state) && after.world.handed == #[a] do
      throw (IO.userError "setter throw lost state or assigned the callback a second handle")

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
  checkWriteHandoff
  checkRealmReplacement
  checkIdentity
  checkFallback
  checkReentry
  checkObjectReentry
  unless preservesInteractionOrder do
    throw (IO.userError "the evaluator did not preserve property, host-call, and throw order")

end
