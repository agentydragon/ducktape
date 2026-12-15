module

public import Operations.Graph
public import Operations.Reference
public import Operations.UnitTrace
import EsmSplit.CoreJS.SyntaxMatch
public import EsmSplit.CoreJS.ThrowEquivalent
public import EsmSplit.Lower

public section


/-! A pure trace of a linked Operations graph, with each completed or failing
unit resolved back to its source node. Editor-specific worlds and reporting
stay with their caller. -/

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- The evaluator schedule of a checked graph link, with its source identities. -/
def linkedUnitsOf {p w display} (link : CheckedLink p w display) : List LinkedUnit :=
  unitsOf link.linked

/-- A synchronous ending in the program's own unit schedule. Stops and
fuel exhaustion cannot witness either ending. -/
@[expose]
def StartupTrace {p w display} (link : CheckedLink p w display) (fuel : Nat)
    (final : State w) (ending : Except Val Unit) : Prop :=
  let trace := traceUnits fuel 0 (unitsOf link.linked) link.ready
  match ending with
  | .ok () => ∃ n, trace = .normal n final
  | .error value => ∃ n u, trace = .stopped n final u (.threw value)

/-- An all-outcomes proof transfers the exact completed or throwing linked
trace at the same bound and with the same final state. Other stops, including
fuel exhaustion, are not startup traces. -/
theorem StartupTrace.transfer {ps before after w display fuel final ending}
    (runs : Strength.Holds .allOutcomes (HostPromise.Worlds ps) before after)
    (admitted : HostPromise.Worlds ps w) (source : CheckedLink before w display)
    (trace : StartupTrace source fuel final ending) :
    ∃ target : CheckedLink after w display, StartupTrace target fuel final ending := by
  cases ending with
  | ok result =>
    cases result
    obtain ⟨_, done⟩ := trace
    let matched := certifiedStartup runs admitted (traceProgram_normal source done)
    obtain ⟨target, complete⟩ := matched.trace
    exact ⟨target, (unitsOf target.linked).length, complete⟩
  | error value =>
    obtain ⟨_, _, failed⟩ := trace
    obtain ⟨_, target, stopped⟩ := certifiedThrow runs admitted source failed
    exact ⟨target, stopped⟩

/-- One source trace determines both the candidate ending and every
subsequent live entry read, including a read that throws. -/
theorem Checked.startupTraceRead {ps before after allow w display fuel final ending}
    (checked : Checked ps before after allow) (exactRun : checked.proof.strength = .allOutcomes)
    (admitted : HostPromise.Worlds ps w) (source : CheckedLink before w display)
    (trace : StartupTrace source fuel final ending) :
    (∃ target : CheckedLink after w display, StartupTrace target fuel final ending) ∧
      ∀ cells, LinkedBehavior.exports w before = some cells → ∀ name addr, (name, addr) ∈ cells →
        StartupRead after display fuel name addr ending (readCell addr final) := by
  have runs : Strength.Holds .allOutcomes (HostPromise.Worlds ps) before after := exactRun ▸ checked.proof.holds
  refine ⟨StartupTrace.transfer runs admitted source trace, ?_⟩
  cases ending with
  | ok =>
    obtain ⟨_, done⟩ := trace
    have normal := traceProgram_normal source done
    intro cells resolved name addr member
    exact (checked.startupRead exactRun admitted display fuel name addr (.ok ()) _).mp
      ⟨⟨cells, resolved, member⟩, final, normal, rfl⟩
  | error value =>
    obtain ⟨_, _, failed⟩ := trace
    obtain ⟨thrown, _, _⟩ := certifiedThrow runs admitted source failed
    intro cells resolved name addr member
    exact (checked.startupRead exactRun admitted display fuel name addr (.error value) _).mp
      ⟨⟨cells, resolved, member⟩, final, (runs w admitted display fuel).trans thrown, rfl⟩

/-- A checked replay may use a specialized step at the current site, but it
must produce the evaluator's exact result, including its complete state.
Receipts are carried separately; the trace remains usable by the certificate. -/
def replayUnits {α : Type} (fuel : Nat)
    (step : (u : LinkedUnit) → (s : State w) → Except String
      ((r : Res w Flow) ×' Option α × PLift (runUnit fuel u.env u.id u.stmt s = r)))
    (count : Nat) (units : List LinkedUnit) (s : State w) (sites : Array (Nat × α)) :
    Except String ((r : GraphTrace w) ×' Array (Nat × α) × PLift (traceUnits fuel count units s = r)) := do
  match us : units with
  | [] => return ⟨.normal count s, sites, ⟨by simp [us, traceUnits, traceWith]⟩⟩
  | u :: rest =>
    let ⟨r, site, ⟨eq⟩⟩ ← step u s
    let sites := site.elim sites (fun a => sites.push (count, a))
    match result : r with
    | .ok _ t =>
      let ⟨out, receipts, ⟨done⟩⟩ ← replayUnits fuel step (count + 1) rest t sites
      return ⟨out, receipts, ⟨by simpa only [us, traceUnits, traceWith, eq, result] using done⟩⟩
    | .unknown why t => return ⟨.stopped count t u (.unknown why), sites, ⟨by simp [us, traceUnits, traceWith, eq, result]⟩⟩
    | .throw v t => return ⟨.stopped count t u (.threw v), sites, ⟨by simp [us, traceUnits, traceWith, eq, result]⟩⟩
    | .fuel => return ⟨.stopped count s u .fuel, sites, ⟨by simp [us, traceUnits, traceWith, eq, result]⟩⟩
    | .violated why => return ⟨.stopped count s u (.violated why), sites, ⟨by simp [us, traceUnits, traceWith, eq, result]⟩⟩

/-- A completed baseline trace supplies the termination premise for the Operations
certificate, including at up-to-stop strength. Its certified candidate reaches the
same full normal state and cannot stop unknown at any evaluator bound. -/
theorem certified_normal_of_trace {worlds : World → Prop} {strength : Strength}
    {baseline candidate w display fuel count final}
    (accepted : strength.Holds worlds baseline candidate) (hw : worlds w)
    (link : CheckedLink baseline w display)
    (trace : traceUnits fuel 0 (unitsOf link.linked) link.ready = .normal count final) :
    Ends w display candidate (.ok () final) ∧
      ∀ n why s, runProgram w display n candidate ≠ .unknown why s := by
  have hn : Ends w display baseline (.ok () final) :=
    ⟨fuel, traceProgram_normal link trace, by intro h; cases h⟩
  have hc := (accepted.preserves.1 w hw display final).mp hn
  refine ⟨hc, ?_⟩
  intro n why s stopped
  have hu : Ends w display candidate (.unknown why s) := ⟨n, stopped, by intro h; cases h⟩
  cases hc.unique hu

/-- Use the same declaration keys as the source lowering, including its
least-ordinal rule for repeated declarations. Imported aliases have no
declaration key of their own. Only final, accepted renames are printed. -/
def Renames.startupDisplay (renames : Renames) (nodes : Array ESTree.TopLevel) (base : Nat) : Display :=
  if renames.isEmpty then [] else
    let keys := LinkedInput.declaringUnits nodes base none
    renames.filterMap fun (name, _) =>
      keys[name]?.map fun unit => (⟨unit, name⟩, renames.display name)

/-- A graph part keeps the original declaration IDs across moves. -/
def GraphState.startupDisplay (state : GraphState) : Display :=
  state.parts.toList.flatMap fun part =>
    part.renames.startupDisplay part.file.nodes part.base.toNat

/-- An accepted ordered operation connects both template installations to
the source trace under the final display. Every live entry read uses the
same cell and the state left by that completion or throw. -/
theorem GraphState.apply_startupTraceRead {ps entry input state next op existing w fuel final ending}
    (initialized : GraphState.init ps entry input = .ok state)
    (accepted : state.apply op existing = .ok next)
    (ordered : (next.layout.proof matches .ordered _) = true)
    (admitted : HostPromise.Worlds ps w)
    (source : CheckedLink state.installed w next.startupDisplay)
    (trace : StartupTrace source fuel final ending) :
    LinkedInput.installTemplates state.before state.templates = .ok state.installed ∧
    LinkedInput.installTemplates next.checked.program next.templates = .ok next.layout.installed ∧
    (∃ target : CheckedLink next.layout.installed w next.startupDisplay, StartupTrace target fuel final ending) ∧
    ∀ cells, LinkedBehavior.exports w state.installed = some cells → ∀ name addr, (name, addr) ∈ cells →
      StartupRead next.layout.installed next.startupDisplay fuel name addr ending (readCell addr final) := by
  have log := applyAll_snoc (applyAll_nil (·.apply · existing) state) accepted
  let checked : Checked ps state.installed next.layout.installed false :=
    .ordered (apply_orderedLinks accepted ordered)
  exact ⟨init_installation initialized, applyAll_installation initialized log,
    checked.startupTraceRead (Checked.ordered_strength _) admitted source trace⟩

/-- Both installed programs succeeded on the suspending machine, including
their job drains, in the same admitted world and at the same bound. -/
@[expose]
def MatchedStartup (ps : List HostPromise) (before after : Program) (display : Display) : Prop :=
  ∃ w n s, HostPromise.Worlds ps w ∧
    Machine.runProgram true w display n before = .ok () s ∧
    Machine.runProgram true w display n after = .ok () s

theorem StartupCompletes.transfer {ps before after display w fuel}
    (completed : StartupCompletes ps before display w fuel)
    (same : Machine.runProgram true w display fuel before =
      Machine.runProgram true w display fuel after) : MatchedStartup ps before after display := by
  obtain ⟨admitted, final, normal⟩ := completed
  exact ⟨w, fuel, final, admitted, normal, same.symm.trans normal⟩

/-- The file graph has no model-only template provider. Recreate it with the
checked registry and compare the result to the actual target of the proof. -/
def GraphState.checkInstallation (state : GraphState) (actual : Except String Program) :
    Except String (PLift (reinstall actual state.templates = .ok state.layout.installed)) := do
  match installed : reinstall actual state.templates with
  | .error why => throw why
  | .ok candidate =>
    let some ⟨same⟩ := SyntaxMatch.programEq candidate state.layout.installed |
      throw "reread graph with templates differs from the certified installation"
    return ⟨installed.trans (congrArg Except.ok same)⟩

/-- The independently decoded files realize the checked graph. In certified
mode its reinstallation also carries the original startup witness. -/
structure GraphState.Readback (state : GraphState) (placementOnly : Bool)
    (actual : Except String Program) : Prop where
  decoded : actual = .ok state.checked.program
  installed : reinstall actual state.templates = .ok state.layout.installed
  startup : placementOnly = false → ∀ candidate,
    reinstall actual state.templates = .ok candidate →
      MatchedStartup state.promises state.installed candidate state.startupDisplay

/-- Transfer the witness through the installation equality, including for
exact exchanges that don't preserve executable order. -/
theorem GraphState.readback (state : GraphState) {placementOnly : Bool} {actual : Except String Program}
    (read : actual = .ok state.checked.program)
    (installed : reinstall actual state.templates = .ok state.layout.installed)
    (matched : placementOnly = false → MatchedStartup state.promises state.installed state.layout.installed state.startupDisplay) :
    state.Readback placementOnly actual := by
  refine ⟨read, installed, ?_⟩
  intro certified candidate output
  rw [Except.ok.inj (output.symm.trans installed)]
  exact matched certified

/-- For paths without full selector evidence, check the installation
on the actual decoder result before transferring the report. -/
def GraphState.checkReadback (state : GraphState) {placementOnly : Bool} {actual : Except String Program}
    (read : actual = .ok state.checked.program)
    (matched : placementOnly = false → MatchedStartup state.promises state.installed
      state.layout.installed state.startupDisplay) :
    Except String (PLift (state.Readback placementOnly actual)) := do
  let ⟨installed⟩ ← state.checkInstallation actual
  return ⟨state.readback read installed matched⟩

/-- The program obtained by reinstalling a strict readback. Keep the
decoder result and the candidate together, even when the caller computed
the candidate independently. A placement-only readback cannot supply this. -/
structure GraphState.CertifiedOutput (state : GraphState) (actual : Except String Program)
    (output : Program) : Prop where
  files : state.Readback false actual
  installed : reinstall actual state.templates = .ok output

theorem GraphState.Readback.certified {state : GraphState} {actual}
    (files : state.Readback false actual) : state.CertifiedOutput actual state.layout.installed :=
  ⟨files, files.installed⟩

theorem GraphState.CertifiedOutput.target {state : GraphState} {actual output}
    (checked : state.CertifiedOutput actual output) : output = state.layout.installed :=
  Except.ok.inj (checked.installed.symm.trans checked.files.installed)

/-- Source identity and declarations for one linked unit. `node` is the exact
source node, while `module` and `ordinal` provide its stable human-readable
location. -/
structure TraceUnitReport where
  id : GraphUnitId
  module : String
  ordinal : FileUnitOrdinal
  declarations : List String
  node : ESTree.TopLevel
  /-- This row allocates a template object; the source statement itself has not run. -/
  templatePart : Option Nat := none
  deriving BEq

/-- Only rows of the installed, model-only provider use a template site as
their source location. An unmapped ordinary unit is still an error. -/
private def GraphState.templateLocations (state : GraphState) :
    Except String (Std.HashMap Nat LinkedInput.TemplateSite) := do
  let some provider := state.installed.find templateProviderName | return {}
  let sites := Std.HashMap.ofList (state.templates.map fun site => (site.binding, site))
  let mut locations : Std.HashMap Nat LinkedInput.TemplateSite := {}
  for (id, stmt) in provider.body do
    let .decl .const name _ := stmt | throw "unexpected template provider row"
    let some site := sites[name]? | throw s!"no source site for template provider binding {name}"
    locations := locations.insert id site
  return locations

private def GraphState.traceUnitReport (state : GraphState) (sites : Std.HashMap Nat LinkedInput.TemplateSite)
    (unit : LinkedUnit) : Except String TraceUnitReport := do
  let site := sites[unit.id]?
  let source ← state.locateUnitSource (GraphUnitId.ofNat ((site.map (·.unit)).getD unit.id))
  return {
    id := GraphUnitId.ofNat unit.id
    module := source.module
    ordinal := source.ordinal
    declarations := Lower.topDefs source.node.item
    node := source.node
    templatePart := site.map (·.part)
  }

/-- The completed source prefix and, when evaluation stops, the actionable
source node that failed. -/
structure GraphTraceReport where
  completed : Array TraceUnitReport
  failed : Option TraceUnitReport

def GraphTraceReport.count (report : GraphTraceReport) : Nat :=
  report.completed.size

/-- Resolve the successful prefix and the first failing unit of a trace. -/
def GraphState.reportTrace (state : GraphState) (units : List LinkedUnit) (trace : GraphTrace w) :
    Except String GraphTraceReport := do
  let (count, failedUnit) := match trace with
    | .normal count _ => (count, none)
    | .stopped count _ unit _ => (count, some unit)
  if count > units.length then
    throw "trace completed count exceeds the schedule"
  let sites ← state.templateLocations
  let failed ← match failedUnit with
    | none =>
      if count != units.length then
        throw "normal trace did not complete the schedule"
      pure none
    | some unit => do
      let some expected := units[count]? |
        throw "trace stopped without a failing scheduled unit"
      unless expected.id == unit.id do
        throw "trace stopped at a unit outside the completed prefix"
      some <$> state.traceUnitReport sites unit
  let completed ← (units.take count).mapM (state.traceUnitReport sites)
  return { completed := completed.toArray, failed }

end EsmSplit.Approaches.Operations

end
