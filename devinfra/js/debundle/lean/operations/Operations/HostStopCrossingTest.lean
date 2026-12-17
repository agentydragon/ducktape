module

import Operations.EnumCrossing
import Operations.Graph
import Operations.HostStopCrossing
import Operations.OperationLog
import Operations.Reference
import Operations.TraceObservation
import EsmSplit.CoreJS.DenseArraySpread
import EsmSplit.CoreJS.JobObservation
import NativeJs.Input

open CoreJS EsmSplit.Approaches.Operations
open CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation

private def parseGraph (text source : String) (ps : List HostPromise) : IO GraphState := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let file ← IO.ofExcept (GraphModule.fromAST source parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  IO.ofExcept (GraphState.init ps source input)

private def parseMove (text : String) (move : MoveOperation) (ps : List HostPromise) : IO (Program × Program) := do
  let graph ← parseGraph text move.source ps
  let moved ← IO.ofExcept ((graph.apply (.move move) []).mapError (·.reason))
  return (graph.installed, moved.layout.installed)

private theorem hidden {w : World} {s : State w} (empty : s.world.handed = #[]) :
    View s .undef = fun _ => none := by
  have absent {node} (h : Exposed s .undef node) : False := by
    induction h with
    | handed h => simp [empty] at h
    | thrown h => simp [Val.nodes] at h
    | edge _ _ ih => exact ih
  funext node
  exact ite_eq_right absent

private def atHook (w : World) [Subsingleton w.σ] (p : Program) :
    IO {s : State w // checkpointRun .completed w [] 128 p = .unknown (.unansweredHostRef (.binding "hook")) s ∧
      s.out = #[] ∧ s.world = ⟨w.init, #[]⟩ ∧ View s .undef = fun _ => none} := do
  match run : checkpointRun .completed w [] 128 p with
  | .unknown (.unansweredHostRef (.binding "hook")) s =>
    if quiet : s.out = #[] ∧ s.world.handed = #[] then
      return ⟨s, run, quiet.1, by
        change Host.mk s.world.state s.world.handed = _
        rw [quiet.2, Subsingleton.elim s.world.state w.init], hidden quiet.2⟩
    throw (IO.userError "unexpected output or handed object before hook")
  | _ => throw (IO.userError "expected the unanswered hook binding")

private def retained {w : World} {p : Program} {s : State w} {why : UnknownReason} {fuel : Nat}
    (run : checkpointRun .completed w [] fuel p = .unknown why s) (cell : Addr) (v : Val) :
    IO (PLift (∀ n obs, Observes (Machine.runProgram w [] n p) .stop obs →
      obs.retained (.cell cell) = some (.inr ⟨some v, true⟩))) := do
  match queue : s.jobs.toList with
  | [.reaction .fulfill none (some (.obj handler)) arg] =>
    match found : s.objAt handler with
    | some obj =>
      match saved : obj.code with
      | some (.awaitContinuation frames _ false) =>
        if capture : HeapNode.cell cell ∈ frames.flatMap Frame.nodes then
          if live : s.cellAt cell = some ⟨some v, true⟩ then
            return ⟨by
              have kept : Retained s (.cell cell) :=
                .ofAwaitFrame (kind := .fulfill) (capability := none) (arg := arg)
                  (Array.mem_toList_iff.mp (by rw [queue]; simp)) found saved capture
              intro n obs seen
              have read := (checkpointRun_retained (actual := .stop) (v := .undef) run ⟨rfl, rfl⟩
                kept .stop obs.jobs (obs.retained (.cell cell))).mp ⟨n, obs, seen, rfl, rfl⟩
              simpa [content, live] using read.2.2⟩
        throw (IO.userError "wrong saved binding")
      | _ => throw (IO.userError "expected a saved await continuation")
    | _ => throw (IO.userError "missing reaction handler")
  | _ => throw (IO.userError "expected one queued fulfillment")

private def checkSpread {w : World} (hw : HostPromise.Worlds [.nativeArrayIteration] w)
    (a b : Program) : IO Unit := do
  for p in [a, b] do
    let linked ← IO.ofExcept (LinkedBehavior.checkLink p)
    let some ⟨_native⟩ := nativeArrayIteration? (linked.forWorld w []).ready
      | throw (IO.userError "missing native iterator or next descriptor")
  let some ⟨_proof⟩ := HostStopCrossing.refute? hw .tdz "hook" a b "prefixes" 128
    | throw (IO.userError "expected TDZ versus the spread object at hook")

private def checkRoots {w : World} (hw : HostPromise.Worlds [.nativeArrayIteration] w) [Subsingleton w.σ]
    (a b : Program) : IO Unit := do
  checkSpread hw a b
  let ⟨s, _, left⟩ ← atHook w a
  let ⟨t, _, right⟩ ← atHook w b
  let some ⟨cell, _⟩ := NormalExport.sharedAddress? w a b "prefixes"
    | throw (IO.userError "missing prefixes")
  unless (s.cellAt cell).isSome && NormalExport.value s cell == none &&
      (NormalExport.value t cell matches some (.obj _)) do
    throw (IO.userError "expected an uninitialized binding versus an allocation")
  let .isTrue empty := (inferInstance : Decidable (s.jobs = #[] ∧ t.jobs = #[]))
    | throw (IO.userError "spread queued work")
  have _same : snapshot s .undef = snapshot t .undef :=
    (snapshot_empty.mpr ⟨left.1, left.2.1, empty.1, left.2.2⟩).trans
      (snapshot_empty.mpr ⟨right.1, right.2.1, empty.2, right.2.2⟩).symm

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
  let ⟨old⟩ ← retained beforeRun live .undef
  let ⟨new⟩ ← retained afterRun live (.num 1)
  have _sameRoots : u.out = v.out ∧ u.world = v.world ∧ u.jobs = v.jobs ∧ View u .undef = View v .undef :=
    ⟨first.1.trans second.1.symm, first.2.1.trans second.2.1.symm, queue, first.2.2.trans second.2.2.symm⟩
  -- Even at different budgets the programs cannot share a stop observation.
  have _different : ¬ ∃ n m obs, Observes (Machine.runProgram w [] n before) .stop obs ∧
      Observes (Machine.runProgram w [] m after) .stop obs := by
    rintro ⟨n, m, obs, one, two⟩
    have mismatch := (old n obs one).symm.trans (new m obs two)
    simp at mismatch
  pure ()

public def main (args : List String) : IO Unit := do
  let kind :: entry :: log :: keys := args | throw (IO.userError "expected kind, entry and operations")
  let json ← IO.ofExcept (Lean.Json.parse (← IO.FS.readFile log))
  let [.move move] ← IO.ofExcept (Operation.parseLog json) | throw (IO.userError "expected one move")
  let programs := parseMove (← IO.FS.readFile entry) move
  match kind, keys with
  | "enum", _ =>
    let (a, b) ← programs (EnumCrossing.promises keys)
    let some ⟨_proof⟩ := HostStopCrossing.refute? (EnumCrossing.admitted keys) .undefined "hook" a b "Kind" 128
      | throw (IO.userError "expected undefined versus the enum object at hook")
  | "spread", [] =>
    let (a, b) ← programs [.nativeArrayIteration]
    checkSpread (nativeIteration_sealed ECMAScriptStartup.world) a b
    letI : Subsingleton World.probe.σ := inferInstanceAs (Subsingleton Unit)
    checkRoots (nativeIteration_sealed World.probe) a b
  | _, _ => throw (IO.userError "expected enum with absent keys or spread")
