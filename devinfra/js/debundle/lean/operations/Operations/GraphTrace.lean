import Operations.Graph
import EsmSplit.CoreJS.Eval
import EsmSplit.CoreJS.ThrowEquivalent
import EsmSplit.Lower

/-! A pure trace of a linked Operations graph, with each completed or failing
unit resolved back to its source node. Editor-specific worlds and reporting
stay with their caller. -/

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- The evaluator schedule of a checked graph link, with its source identities. -/
def linkedUnitsOf {p w display} (link : CheckedLink p w display) : List LinkedUnit :=
  unitsOf link.linked

inductive GraphTraceStop where
  | unknown (reason : String)
  | threw (value : Val)
  | fuel
  | violated (promise : String)

inductive GraphTrace (w : World) where
  | normal (completed : Nat) (state : State w)
  | stopped (completed : Nat) (state : State w) (unit : LinkedUnit) (ending : GraphTraceStop)

/-- Count only units which actually return. On failure, retain the unit and
the diagnostic state, including host calls made by the failing unit. -/
def traceUnits (fuel : Nat) (count : Nat) (units : List LinkedUnit) (s : State w) : GraphTrace w :=
  match units with
  | [] => .normal count s
  | unit :: rest =>
    match runUnit fuel unit.env unit.id unit.stmt s with
    | .ok _ t => traceUnits fuel (count + 1) rest t
    | .unknown reason t => .stopped count t unit (.unknown reason.message)
    | .throw value t => .stopped count t unit (.threw value)
    | .fuel => .stopped count s unit .fuel
    | .violated promise => .stopped count s unit (.violated promise)

/-- A checked replay may use a specialized step at the current site, but it
must produce the evaluator's exact result, including its complete state.
Receipts are carried separately; the trace remains usable by the certificate. -/
def replayUnits {α : Type} (fuel : Nat)
    (step : (u : LinkedUnit) → (s : State w) → Except String
      ((r : Res w Flow) ×' Option α × PLift (runUnit fuel u.env u.id u.stmt s = r)))
    (count : Nat) (units : List LinkedUnit) (s : State w) (sites : Array (Nat × α)) :
    Except String ((r : GraphTrace w) ×' Array (Nat × α) × PLift (traceUnits fuel count units s = r)) := do
  match us : units with
  | [] => return ⟨.normal count s, sites, ⟨by simp [us, traceUnits]⟩⟩
  | u :: rest =>
    let ⟨r, site, ⟨eq⟩⟩ ← step u s
    let sites := site.elim sites (fun a => sites.push (count, a))
    match result : r with
    | .ok _ t =>
      let ⟨out, receipts, ⟨done⟩⟩ ← replayUnits fuel step (count + 1) rest t sites
      return ⟨out, receipts, ⟨by simpa only [us, traceUnits, eq, result] using done⟩⟩
    | .unknown why t => return ⟨.stopped count t u (.unknown why.message), sites, ⟨by simp [us, traceUnits, eq, result]⟩⟩
    | .throw v t => return ⟨.stopped count t u (.threw v), sites, ⟨by simp [us, traceUnits, eq, result]⟩⟩
    | .fuel => return ⟨.stopped count s u .fuel, sites, ⟨by simp [us, traceUnits, eq, result]⟩⟩
    | .violated why => return ⟨.stopped count s u (.violated why), sites, ⟨by simp [us, traceUnits, eq, result]⟩⟩

/-- A normal trace counts the complete schedule and has the exact final state
of the evaluator used in the placement theorem. -/
theorem traceUnits_normal {fuel start units s count final}
    (h : traceUnits (w := w) fuel start units s = .normal count final) :
    count = start + units.length ∧ runUnits fuel units s = .ok () final := by
  induction units generalizing start s with
  | nil =>
    simp only [traceUnits, GraphTrace.normal.injEq] at h
    obtain ⟨rfl, rfl⟩ := h
    exact ⟨rfl, rfl⟩
  | cons unit rest ih =>
    rcases unit with ⟨id, stmt, env⟩
    cases step : runUnit fuel env id stmt s with
    | ok flow t =>
      simp only [traceUnits, LinkedUnit.env, LinkedUnit.id, LinkedUnit.stmt, step] at h
      obtain ⟨hc, hr⟩ := ih h
      exact ⟨by simpa [Nat.add_assoc, Nat.add_comm, Nat.add_left_comm] using hc,
        by simpa [runUnits, M.bind_apply, step] using hr⟩
    | throw _ _ | unknown _ _ | fuel | violated _ =>
      simp [traceUnits, LinkedUnit.env, LinkedUnit.id, LinkedUnit.stmt, step] at h

theorem traceProgram_normal {p w display fuel count final} (link : CheckedLink p w display)
    (h : traceUnits fuel 0 (unitsOf link.linked) link.ready = .normal count final) :
    runProgram w display fuel p = .ok () final := by
  rw [run_after_link fuel link]
  exact (traceUnits_normal h).2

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
