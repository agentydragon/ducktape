module

import Checker.Startup.ExecutionBudget
public import Cli.Args
public import Cli.Reporting.Guarantee
public import Checker.Startup.Deployment
public import Checker.Startup.DeploymentRequest
public import Checker.Graph.HostUse
public import Checker.Graph.PromiseLapse
public import Checker.Graph.Trace
public import Checker.Startup.DeploymentStartup
public import Checker.Graph.Transition
public import Checker.Statement.FreshGlobal
public import Checker.Graph.Move
public import Checker.Startup.NodeVm
public import Checker.Startup.Reference
public import Checker.Compare.MissingLines

public section

open Debundle.Request Debundle.Checker

open Lean (Json)

namespace Debundle.Cli

/-- A CLI refusal position; the checker itself never assigns operation IDs. -/
inductive RefusalPosition where
  | layout
  | rename (preceding position : Nat)
  deriving Inhabited, Repr, DecidableEq

structure IndexedRefusal where
  position : RefusalPosition
  refusal : Refusal

/-- Convert a stage position to the stable operation ID used in diagnostics. -/
def IndexedRefusal.operationId (r : IndexedRefusal) : Nat :=
  match r.position with
  | .layout => 1
  | .rename preceding position => preceding + position

/-- Preserve the command-line refusal text while keeping operation IDs out of
the checker result itself. -/
instance : ToString IndexedRefusal := ⟨fun r =>
  s!"operation {r.operationId}: {r.refusal.reason}"⟩

/-- Record a refused layout check in `refusal` before failing. -/
def ofCheck (refusal : IndexedRefusal → IO Unit) (finding : String → Json → IO Unit := fun _ _ => pure ()) :
    Except IndexedRefusal α → IO α
  | .ok value => pure value
  | .error refused => do
    refusal refused
    finding "refusal" (Json.mkObj [("reason", .str refused.refusal.reason)])
    throw (IO.userError (toString refused))

/-- Linked unit ids: a move's units are ordinals of the original file of its source module. -/
private def _root_.Debundle.Checker.GraphState.unitIds (state : GraphState) : MoveOperation → List Nat := Id.run do
  let mut owners : Std.HashMap String GraphUnitId := {}
  for part in state.parts do
    for m in part.modules do
      unless owners.contains m.name do owners := owners.insert m.name part.base
  return fun move =>
    match owners[move.source]? with
    | some base => move.units.map fun unit =>
        (GraphUnitId.forOrdinal base (FileUnitOrdinal.ofNat unit)).toNat
    | none => []

private def _root_.Debundle.Checker.GraphView.locate (state : GraphView) (id : Nat) : Option ReferenceLocation :=
  (state.locateUnit (GraphUnitId.ofNat id)).map fun (source, ordinal) =>
    ⟨source, ordinal.toNat, unitRange state.nodes id⟩

def _root_.Debundle.Checker.Deployment.profile : Deployment → CoreJS.HostProfile
  | .standalone => .standaloneECMAScript
  | _ => .openWorldReferences

@[expose] def _root_.Debundle.Checker.Deployment.world (d : Deployment) (ps : List CoreJS.HostPromise) : CoreJS.World :=
  match d with
  | .window d => d.world
  | .nodeVm observations => nodeVmWorld ps observations
  | .nodeNativeSource observations => observations.world (referenceWorld ps)
  | .reference errorRealm allowCompilation keys absent =>
    let base := referenceWorld ps errorRealm allowCompilation
    if keys.isEmpty && absent.isEmpty then base
    else FreshGlobal.without (FreshGlobal.world base keys) absent
  | .standalone =>
    let base := referenceWorld []
    -- Observe the intrinsic, never the mutable global binding. Writes to the
    -- host function stop; the prototype itself is an ordinary heap object.
    { base with hostRef := fun ref state =>
        match ref with
        | .property CoreJS.IntrinsicName.array "isArray" => some (.identity CoreJS.Array.isArrayHandle, state)
        | .property CoreJS.IntrinsicName.array "prototype" => some (.identity CoreJS.Array.prototypeHandle, state)
        | _ => base.hostRef ref state }

def _root_.Debundle.Checker.Deployment.json? : Deployment → Option Json
  | .reference .. => none
  | .standalone => some standaloneJson
  | .nodeNativeSource observations => some (nodeJson observations false)
  | .nodeVm observations => some (nodeJson observations true)
  | .window d => some d.json

def _root_.Debundle.Checker.Deployment.startup? : Deployment → Option WindowDeployment
  | .window d => if d.checkStartup then some d else none
  | _ => none

theorem _root_.Debundle.Checker.Deployment.startup_eq_window {deployment : Deployment} {d : WindowDeployment}
    (selected : deployment.startup? = some d) : deployment = .window d := by
  cases deployment with
  | window configured =>
    cases check : configured.checkStartup with
    | false => simp [Deployment.startup?, check] at selected
    | true =>
      have same : configured = d := Option.some.inj (by simpa [Deployment.startup?, check] using selected)
      subst d
      rfl
  | reference errorRealm allowCompilation freshGlobals absentGlobals =>
    simp [Deployment.startup?] at selected
  | standalone => simp [Deployment.startup?] at selected
  | nodeNativeSource observations => simp [Deployment.startup?] at selected
  | nodeVm observations => simp [Deployment.startup?] at selected

/-- The comparison uses one display for both orders. Inspect the final
display tables, not the flag or the history of requested edits. -/
inductive ComparisonBasis where
  | original
  | renamed

def _root_.Debundle.Checker.GraphState.comparisonBasis (state : GraphState) : ComparisonBasis :=
  if state.parts.any (fun part => !part.renames.isEmpty) then .renamed else .original

def ComparisonBasis.fields (basis : ComparisonBasis) : List (String × Json) :=
  let input := match basis with
    | .original => "original_binding_spellings"
    | .renamed => "input_with_output_spellings"
  [("presentation", .str "common_display"), ("comparisonBasis", .str input)]

/-- Inputs that determine the startup and publication claims. -/
structure CheckContext where
  goal : PublicationGoal
  deployment : Deployment

structure ReportSink extends CheckContext where
  host : AuthoredSpec.HostSpec
  budgetMs : UInt32
  report : IO.Ref (Option Report)
  frameMap : Option (IO.Ref (Option Json)) := none
  warnings : IO.Ref (List Json)
  /-- Machine-readable findings stream independently of the final stdout verdict. -/
  finding : String → Json → IO Unit := fun _ _ => pure ()

def ReportSink.emitFinding (sink : ReportSink) (kind : String) (claims : Json) : IO Unit :=
  sink.finding kind claims

private def ReportSink.warn (sink : ReportSink) (warning : Json) : IO Unit := do
  sink.warnings.modify (· ++ [warning])
  sink.emitFinding "warning" warning

def ReportSink.warnRenames (sink : ReportSink) (basis : ComparisonBasis) : IO Unit := do
  if let .renamed := basis then
    sink.warn <| Json.mkObj [("kind", .str "renamed_bindings"), ("reason", .str <|
      "Debundle compares both programs using the output spellings. " ++
      "The input as written can behave differently, e.g. when code reads a function or class .name.")]

/-- Say at which statement the comparison drops the host promises. -/
def ReportSink.warnLapse (sink : ReportSink) (initial : LinkedGraph) : IO Unit := do
  if let some lapse := initial.promiseLapse? then
    let place := match initial.locate lapse.unit.toNat with
      | some { module, ordinal, range } => [("module", Json.str module), ("unit", Lean.toJson ordinal)] ++
          range.toList.map fun range => ("range", Lean.toJson range)
      | none => []
    let warning := Json.mkObj ([("kind", Json.str "host_promises_dropped"), ("reason", .str lapse.reason)] ++ place)
    sink.warn warning

/-- Name the entries of the `host` section that the check did not need. -/
def ReportSink.warnUnused (sink : ReportSink) (entries : List HostEntry) : IO Unit := do
  let unused := entries.filter (!·.used)
  unless unused.isEmpty do
    let names := ", ".intercalate (unused.map fun e => s!"`{e.key}: {e.entry}`")
    let warning := Json.mkObj [("kind", .str "host_lines_unused"), ("reason", .str <|
      s!"The check did not need these entries of the `host` section: {names}. Without them the result holds for more hosts.")]
    sink.warn warning

private def CheckContext.worldName (context : CheckContext) : String :=
  if context.deployment.json?.isSome then "deployment" else "reference"

def CheckContext.normalStartup (context : CheckContext) : Json :=
  Json.mkObj [("world", .str context.worldName), ("end", .str "normal"), ("candidateCertifiedNormal", .bool true)]

/-- Name what kept the original from certifying a normal startup. -/
private def sourceBlocker {ps p d w} (run : ReferenceRun ps p d w referenceFuel) : String :=
  match run.ending with
  | .normal => "world_admission"
  | .budget => "reference_timeout"
  | .threw .. => "source_throw"
  | .stopped stop .. | .drain stop =>
    match stop with
    | .unknown (.resource _) => "resource_limit"
    | .unknown (.model _) => "missing_semantics"
    | .unknown (.world _) | .unknown (.unansweredHostRef _) | .unknown (.unansweredTypeof _) => "reference_world"
    | .fuel => "machine_fuel"
    | .violated _ => "promise_violated"
    | .engineError _ => "engine_error"

private def ReportSink.failStartup (sink : ReportSink) (blocker reason : String) : IO α := do
  sink.report.modify fun current => current.map fun r => { r with startupBlocker := some blocker }
  sink.emitFinding "startup_refusal" (Json.mkObj [
    ("blocker", .str blocker), ("reason", .str reason)])
  throw (IO.userError reason)

/-- Strict publication needs a startup that ends normally. The comparison then
carries it over to the split. -/
abbrev GraphReport (context : CheckContext) (state : GraphState) : Prop :=
  context.goal.skipStartup = false →
    MatchedStartup state.promises state.installed state.layout.installed state.startupDisplay

/-- The original's completed run in the selected deployment. -/
abbrev SourceRun (context : CheckContext) (state : GraphState) :=
  ReferenceExecution state.promises state.installed state.startupDisplay
    ((CoreJS.HostPromise.premisesFor state.promises).startupWorld (context.deployment.world state.promises)) referenceFuel

/-- Tie the startup report to the state passed to the selector and output checks. -/
structure ReportedGraph (context : CheckContext) where
  val : GraphState
  property : GraphReport context val
  source : Option (SourceRun context val)

/-- Report what is proved about the accepted layout, and run the original
once unless only the comparison was asked for. -/
def _root_.Debundle.Checker.GraphState.report (state : GraphState) (sink : ReportSink) :
    IO (PLift (GraphReport sink.toCheckContext state) × Option (SourceRun sink.toCheckContext state)) := do
  let hostEntries := state.hostEntries sink.host (sink.goal != .equivalence)
  sink.warnUnused hostEntries
  let report : Report := {
    entry := state.installed.entry, promised := state.layout.promised, hostEntries
    coverage := .unknown }
  sink.report.set (some report)
  sink.emitFinding "proof" <| Json.mkObj <|
    ("hostPromisesUsed", .bool state.layout.promised) :: state.comparisonBasis.fields
  if equivalence : sink.goal = .equivalence then
    return (⟨by simp [GraphReport, equivalence, PublicationGoal.skipStartup]⟩, none)
  let (run, execution) ← ReferenceRun.bounded state.originalLink sink.budgetMs state.promises
    (sink.deployment.world state.promises) state.startupDisplay
  let missing := run.ending.unanswered?.bind (Relational.answeringLines? state.promises)
  let reference := run.toJson state.locate sink.toCheckContext.worldName
  sink.report.set (some { report with
    coverage := coverageOf run state.unitIds state.layout.moves
    reference := some <| match missing with
      | some lines => reference.setObjVal! "missingHostLines" lines.toJson
      | none => reference })
  if preview : sink.goal.skipStartup = true then
    return (⟨by simp [GraphReport, preview]⟩, none)
  match run.certificate with
  | .error why =>
    let hint := (missing.map fun lines => s!". This read would have an answer if the spec's `host` section had {lines.text}. \
      Add that only if it is true of every host that runs the program.").getD ""
    sink.failStartup (sourceBlocker run) (why ++ hint)
  | .ok ⟨completed⟩ =>
    return (⟨fun _ => ⟨_, _, completed.transfer
      fun r => (state.layout.certified.before _ completed.1 state.startupDisplay r).mp⟩⟩, execution)

end Debundle.Cli

end
