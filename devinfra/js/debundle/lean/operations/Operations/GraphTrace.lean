module

public import Operations.Graph
public import Operations.Reference
public import Operations.UnitTrace
import EsmSplit.CoreJS.SyntaxMatch
public import EsmSplit.Lower

public section


/-! A pure trace of a linked Operations graph, with each completed or failing
unit resolved back to its source node. Editor-specific worlds and reporting
stay with their caller. -/

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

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

/-- Preserve the schedule check at the same world and bound as the
normal startup. A common final state alone cannot recover pending jobs. -/
structure StartupAt (ps : List HostPromise) (before after : Program) (display : Display)
    (w : World) (fuel : Nat) : Prop where
  admitted : HostPromise.Worlds ps w
  checkpoint : beforeJobs w display fuel before = beforeJobs w display fuel after
  normal : ∃ final, Machine.runProgram w display fuel before = .ok () final ∧
    Machine.runProgram w display fuel after = .ok () final

/-- The CLI hides the chosen world and bound after checking both programs. -/
@[expose]
def MatchedStartup (ps : List HostPromise) (before after : Program) (display : Display) : Prop :=
  ∃ w fuel, StartupAt ps before after display w fuel

theorem StartupCompletes.transfer {ps before after display w fuel}
    (completed : StartupCompletes ps before display w fuel)
    (same : beforeJobs w display fuel before = beforeJobs w display fuel after) :
    StartupAt ps before after display w fuel := by
  obtain ⟨admitted, final, normal⟩ := completed
  exact ⟨admitted, same, final, normal, (MachineCheckpoint.transfer same).symm.trans normal⟩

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

/-- A client may use any public name, including aliases, and inspect the
actual state just before draining jobs. Export list order is immaterial. -/
@[expose]
def CheckpointObservation {p : Program} {w : World} {d : Display}
    (link : CheckedLink p w d) (owner : String) (fuel : Nat) (paused : State w)
    (client : (Name → Option Addr) → State w → Prop) : Prop :=
  beforeJobs w d fuel p = .ok () paused ∧
    ∃ rows, EntryExports.resolve owner link.linked = .ok rows ∧ (rows.map Prod.fst).Nodup ∧
      client (fun name => rows.lookup name) paused

/-- Strict readback retains the checked checkpoint for this installation.
The selected world and fuel stay scoped to that startup witness. -/
theorem GraphState.CertifiedOutput.startup {state : GraphState} {actual output}
    (files : state.CertifiedOutput actual output) :
    ∃ w fuel, StartupAt state.promises state.installed output state.startupDisplay w fuel :=
  files.files.startup rfl _ files.installed

/-- Transport a source observation through strict readback without
rechecking the schedule or executing the candidate. The original module
must expose an unambiguous namespace for lookup to respect permutation. -/
theorem GraphState.CertifiedOutput.observe {state : GraphState} {actual output w fuel}
    (files : state.CertifiedOutput actual output)
    (startup : StartupAt state.promises state.installed output state.startupDisplay w fuel)
    (source : CheckedLink state.installed w state.startupDisplay)
    (target : CheckedLink output w state.startupDisplay)
    {original : CoreJS.Module} (member : original ∈ state.before.modules)
    {paused client} (h : CheckpointObservation source original.name fuel paused client) :
    CheckpointObservation target original.name fuel paused client := by
  obtain rfl := files.target
  obtain ⟨hit, rows, resolved, unique, seen⟩ := h
  obtain ⟨published, found, perm⟩ :=
    state.preservesPublicExports source target original member rows resolved
  have keys := (perm.map Prod.fst).nodup_iff.mp unique
  refine ⟨startup.checkpoint.symm.trans hit, published, found, keys, ?_⟩
  have same : (fun name => published.lookup name) = (fun name => rows.lookup name) := by
    funext name
    change published.lookup name = rows.lookup name
    cases lookup : rows.lookup name with
    | none =>
      exact lookup_none_iff_not_mem_keys.mpr fun mem =>
        lookup_none_iff_not_mem_keys.mp lookup ((perm.map Prod.fst).mem_iff.mpr mem)
    | some a =>
      have mem := perm.mem_iff.mp (lookup_mem lookup)
      exact lookup_of_mem mem fun _ other => nodup_keys keys other mem
  rw [same]
  exact seen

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
