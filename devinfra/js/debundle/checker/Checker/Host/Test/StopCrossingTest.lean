module

import Checker.EnumCrossing
import Checker.Graph
import Checker.Host.StopCrossing
import Request.Parse
import Checker.Reference
import Checker.TraceObservation
import EsmSplit.CoreJS.DenseArraySpread
import EsmSplit.CoreJS.Observation.JobObservation
import EsmSplit.CoreJS.VisibleFrameCheck
import NativeJs.Input

open Debundle.Request

open CoreJS Debundle.Checker
open CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation

private def parseGraph (text source : String) (ps : List HostPromise) : IO GraphState := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let file ← IO.ofExcept (GraphModule.fromAST source parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  IO.ofExcept (GraphState.init ps source input)

private def parseMove (text : String) (request : Operation) (ps : List HostPromise) : IO (Program × Program) := do
  let [source] := request.modules | throw (IO.userError "expected one source")
  let [_] := request.targets | throw (IO.userError "expected one move")
  let graph ← parseGraph text source ps
  let moved ← IO.ofExcept ((graph.apply request []).mapError (·.reason))
  return (graph.installed, moved.layout.installed)

private def atHook (w : World) [Subsingleton w.σ] (p : Program) :
    IO {s : State w // checkpointRun .completed w [] 128 p = .unknown (.unansweredHostRef (.binding "hook")) s ∧
      s.out = #[] ∧ s.world = ⟨w.init, #[]⟩} := do
  match run : checkpointRun .completed w [] 128 p with
  | .unknown (.unansweredHostRef (.binding "hook")) s =>
    if quiet : s.out = #[] ∧ s.world.handed = #[] then
      return ⟨s, run, quiet.1, by
        change Host.mk s.world.state s.world.handed = _
        rw [quiet.2, Subsingleton.elim s.world.state w.init]⟩
    throw (IO.userError "unexpected output or handed object before hook")
  | _ => throw (IO.userError "expected the unanswered hook binding")

private def quietPair (w : World) [Subsingleton w.σ] [DecidableEq w.σ] (a b : Program) :
    IO {states : State w × State w // snapshot states.1 .undef = snapshot states.2 .undef} := do
  let ⟨s, _⟩ ← atHook w a
  let ⟨t, _⟩ ← atHook w b
  unless s.jobs.isEmpty && t.jobs.isEmpty do throw (IO.userError "unexpected queued work at the hook")
  let ⟨frame⟩ ← IO.ofExcept (VisibleFrame.check (fun n => n.addr.region == 0) (fun _ zero => by simp [zero]) []
    [.undef] s t)
  return ⟨(s, t), frame.toVisibleFrame.snapshot_eq (frame.values .undef (by simp))⟩

/-- The parsed move can re-export the tag under a different public
name. Resolve that name on both sides before inspecting the stopped cell. -/
private def checkLiteral (a b : Program) (name : String) : IO Unit := do
  have admitted : HostPromise.Worlds [] World.probe := by simp [HostPromise.Worlds]
  let check := HostStopCrossing.refute? admitted
  let expected := HostStopCrossing.Published.string "y"
  for fuel in [5, 128] do
    let some ⟨_different⟩ := check .tdz expected "hook" a b name fuel
      | throw (IO.userError s!"missing literal crossing at {fuel} ticks")
  for fuel in [:5] do
    for p in [a, b] do
      let .fuel := Machine.runProgram World.probe [] fuel p
        | throw (IO.userError "hook resolved before its fifth tick")
  for (why, hit) in [
      ("exhaustion", (check .tdz expected "hook" a b name 4).isSome),
      ("unchanged schedule", (check .tdz expected "hook" a a name 128).isSome),
      ("reversed crossing", (check .tdz expected "hook" b a name 128).isSome),
      ("unrelated hook", (check .tdz expected "other" a b name 128).isSome),
      ("missing export", (check .tdz expected "hook" a b "missing" 128).isSome),
      ("wrong initial binding", (check .undefined expected "hook" a b name 128).isSome),
      ("object instead of string", (check .tdz .object "hook" a b name 128).isSome),
      ("different string", (check .tdz (.string "x") "hook" a b name 128).isSome)] do
    if hit then throw (IO.userError s!"unexpected literal crossing witness for {why}")
  let ⟨(s, t), _same⟩ ← @quietPair World.probe (inferInstanceAs (Subsingleton Unit)) (inferInstanceAs (DecidableEq Unit)) a b
  let some ⟨cell, _⟩ := NormalExport.sharedAddress? World.probe a b name
    | throw (IO.userError "lost the public tag cell")
  unless s.region == 1 && t.region == 1 && s.cellAt cell == some ⟨none, false⟩ &&
      t.cellAt cell == some ⟨some (.str "y"), false⟩ do
    throw (IO.userError "unexpected stopped region or tag binding")

private def checkSpread {w : World} (hw : HostPromise.Worlds [.nativeArrayIteration] w)
    (a b : Program) : IO Unit := do
  for p in [a, b] do
    let linked ← IO.ofExcept (LinkedBehavior.checkLink p)
    let some ⟨_native⟩ := nativeArrayIteration? (linked.forWorld w []).ready
      | throw (IO.userError "missing native iterator or next descriptor")
  let some ⟨_proof⟩ := HostStopCrossing.refute? hw .tdz .object "hook" a b "prefixes" 128
    | throw (IO.userError "expected TDZ versus the spread object at hook")

private def checkRoots {w : World} (hw : HostPromise.Worlds [.nativeArrayIteration] w) [Subsingleton w.σ] [DecidableEq w.σ]
    (a b : Program) : IO Unit := do
  checkSpread hw a b
  let ⟨(s, t), _same⟩ ← quietPair w a b
  let some ⟨cell, _⟩ := NormalExport.sharedAddress? w a b "prefixes"
    | throw (IO.userError "missing prefixes")
  unless (s.cellAt cell).isSome && NormalExport.value s cell == none &&
      (NormalExport.value t cell matches some (.obj _)) do
    throw (IO.userError "expected an uninitialized binding versus an allocation")

  -- The host cannot see live directly. Only the saved reaction reaches it.
  let program (body : String) : IO Program := do
    let src := "export var live; async function read(){await 0; return live} read(); " ++ body
    return (← parseGraph src "entry.mjs" [.nativeArrayIteration]).installed
  let before ← program "hook(); live = 1;"
  let after ← program "live = 1; hook();"
  let some ⟨live, _⟩ := NormalExport.sharedAddress? w before after "live"
    | throw (IO.userError "missing live")
  let ⟨u, beforeRun, first⟩ ← atHook w before
  let ⟨v, afterRun, second⟩ ← atHook w after
  let .isTrue queue := (inferInstance : Decidable (u.jobs = v.jobs))
    | throw (IO.userError "different queues at hook")
  have _sameRoots : u.out = v.out ∧ u.world = v.world ∧ u.jobs = v.jobs :=
    ⟨first.1.trans second.1.symm, first.2.trans second.2.symm, queue⟩
  for state in [u, v] do
    let [.reaction .fulfill none (some (.obj handler)) (.num 0)] := state.jobs.toList
      | throw (IO.userError "expected one queued fulfillment")
    let some (.awaitContinuation _ _ false) := (state.objAt handler).bind Obj.code
      | throw (IO.userError "missing fulfillment continuation")
    pure ()
  let .isTrue leftCapture := (inferInstance : Decidable (savedByAwait u (.cell live) = true))
    | throw (IO.userError "original handler lost live")
  let .isTrue rightCapture := (inferInstance : Decidable (savedByAwait v (.cell live) = true))
    | throw (IO.userError "moved handler lost live")
  let .isTrue old := (inferInstance : Decidable (u.cellAt live = some ⟨some .undef, true⟩))
    | throw (IO.userError "original ran the write before the hook")
  let .isTrue new := (inferInstance : Decidable (v.cellAt live = some ⟨some (.num 1), true⟩))
    | throw (IO.userError "moved write missing at hook")
  have ⟨_noSharedStop, _notUpToStop⟩ := HostStopCrossing.savedCellMismatch hw beforeRun afterRun
    leftCapture rightCapture old new (by simp)
  pure ()

public def main (args : List String) : IO Unit := do
  let kind :: entry :: log :: keys := args | throw (IO.userError "expected kind, entry and operations")
  let json ← IO.ofExcept (Lean.Json.parse (← IO.FS.readFile log))
  let [move] ← IO.ofExcept (Operation.parseLog json) | throw (IO.userError "expected one move")
  let programs := parseMove (← IO.FS.readFile entry) move
  match kind, keys with
  | "literal", [name] =>
    let (a, b) ← programs []
    checkLiteral a b name
  | "enum", _ =>
    let (a, b) ← programs (EnumCrossing.promises keys)
    let some ⟨_proof⟩ := HostStopCrossing.refute? (EnumCrossing.admitted keys) .undefined .object "hook" a b "Kind" 128
      | throw (IO.userError "expected undefined versus the enum object at hook")
  | "spread", [] =>
    let (a, b) ← programs [.nativeArrayIteration]
    checkSpread (nativeIteration_sealed ECMAScriptStartup.world) a b
    letI : Subsingleton World.probe.σ := inferInstanceAs (Subsingleton Unit)
    letI : DecidableEq World.probe.σ := inferInstanceAs (DecidableEq Unit)
    checkRoots (nativeIteration_sealed World.probe) a b
  | _, _ => throw (IO.userError "expected a literal export, enum with absent keys or spread")
