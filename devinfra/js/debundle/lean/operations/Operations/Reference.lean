module

import Operations.Machine.DenseSpread
import Operations.Machine.Prefix
public import Operations.Machine.Trace
public import EsmSplit.CoreJS.Host.HostAdmission
public import EsmSplit.CoreJS.Modules.LinkWorld
public import EsmSplit.CoreJS.Runtime.Web.Startup
public import Lean.Data.Json

public section

/-! Where a run of the original stops, in one concrete world, to report how
much of each accepted move the guarantee covers. A move's guarantee says
nothing about effects after the source stops (`StopEquivalent`), so a moved
unit that runs after this world's stop has no modeled behavior in this world.
A normal run in a world admitted by the selected promises can also certify
startup completion. -/

namespace EsmSplit.Approaches.Operations

open CoreJS
open CoreJS.LinkedBehavior (CheckedLink)

/-- Stable binding observations do not imply HostEnsureCanCompileStrings.
Only a separately selected isolated reference world permits compilation. -/
def referenceWorld (promises : List HostPromise) (errorRealm : Option ErrorRealmSnapshot := none)
    (allowCompilation := false) : World :=
  let isolated := promises.contains .ecmascriptGlobal && promises.contains .ecmascript
  let realm := ECMAScriptStartup.world {errorRealm} (allowCompilation && isolated)
  let base := { realm with absentRootKeys := realm.absentRootKeys ++ HostPromise.rootGuards promises }
  if !isolated then base else
    { base with
      hostObject := fun name => if name == "globalThis" then some { identity := name } else base.hostObject name
      absentRootKeys := HostPromise.globalAbsentRootKeys promises ++ base.absentRootKeys }

inductive Stop where
  /-- The evaluator reached unsupported code or the reference world declined a request. -/
  | unknown (reason : UnknownReason)
  /-- The unit exceeded the evaluation bound. -/
  | fuel
  /-- The unit modified an object the world seals (`World.sealed`). -/
  | violated (promise : String)
  /-- An engine error went uncaught. Its message is model text, not the engine's, so the
  model claims nothing about it (`StopsWith`). -/
  | engineError (message : String)

inductive Ending where
  | normal
  | threw (unit position : Nat)
  /-- `unit` stopped at schedule `position`. -/
  | stopped (stop : Stop) (unit position : Nat)
  /-- The run did not finish within the wall-clock budget. -/
  | budget
  | drain (stop : Stop)

private def Stop.report : Stop → String × String
  | .unknown reason =>
    let cause := match reason with
      | .world _ | .unansweredHostRef _ => "reference-world"
      | .model _ => "model"
    (cause, reason.message)
  | .fuel => ("fuel", "the evaluation bound ran out")
  | .violated promise => ("promise-violated", promise)
  | .engineError message => ("engine-error", s!"uncaught engine error: {message}")

/-- Only the final state is existential. The diagnostic fixes the admitted
world, accepted display and evaluator bound of the original run. -/
@[expose]
def StartupCompletes (promises : List HostPromise) (original : Program) (display : Display)
    (world : World) (fuel : Nat) : Prop :=
  HostPromise.Worlds promises world ∧ ∃ final, Machine.runProgram world display fuel original = .ok () final

structure ReferenceRun (promises : List HostPromise) (original : Program) (display : Display)
    (world : World) (fuel : Nat) where
  ending : Ending
  /-- The schedule position of each linked unit. -/
  positions : Std.HashMap Nat Nat
  units : Nat
  certificate : Except String (PLift (StartupCompletes promises original display world fuel))

/-- The concrete final state of a normally completed reference execution.
The indexed world and admission proof let deployment checks reuse this state
without comparing worlds that contain functions. -/
structure ReferenceExecution (promises : List HostPromise) (original : Program)
    (display : Display) (world : World) (fuel : Nat) where
  admitted : HostPromise.Worlds promises world
  units : Nat
  final : State world
  completed : Machine.runProgram world display fuel original = .ok () final

/-- Machine transitions per unit/activation, including the frames for
expressions and loop iterations. The timer separately limits total work. -/
@[expose]
def referenceFuel : Nat :=
  1_000_000

/-- Enforce the two heap seals required by the native iteration premise. -/
theorem nativeIteration_sealed (base : World) :
    HostPromise.Worlds [.nativeArrayIteration]
      {base with sealed := [(arrayProto.index, "native-array-iteration"),
        (arrayIteratorProto.index, "native-array-iteration")]} := by
  intro q h
  obtain rfl := List.mem_singleton.mp h
  exact ⟨rfl, rfl⟩

/-- A stable read table cannot establish a heap seal. For a checked closed
spread schedule, run with both native iterator seals enforced from the start.
The machine checks spread descriptors in the state reached by each unit.
The trace must still complete in the selected world, including queued jobs. -/
private def denseWorld? {p : Program} (link : CheckedLink p World.probe []) (base : World) :
    (ps : List HostPromise) → Option { w : World // HostPromise.Worlds ps w }
  | [.nativeArrayIteration] =>
    let units := unitsOf link.linked
    if base.sealed.isEmpty && MachineDenseSpread.closedSpread units &&
        (MachinePrefix.prefixBudget? link.ready units).any (·.threshold ≤ referenceFuel) then
      some ⟨_, nativeIteration_sealed base⟩
    else none
  | _ => none

private inductive ReferenceRun.Selection {p : Program} (link : CheckedLink p World.probe [])
    (promises : List HostPromise) (base : World) where
  | dense (world : World) (admitted : HostPromise.Worlds promises world)
  | ordinary (admitted : Except String (PLift
      (HostPromise.Worlds promises ((HostPromise.premisesFor promises).startupWorld base))))

/-- Select the diagnostic world together with its own admission result.
The closed dense-spread case uses the sealed world, not the fallback. -/
private def ReferenceRun.selection {p : Program} (link : CheckedLink p World.probe [])
    (promises : List HostPromise) (base : World) : ReferenceRun.Selection link promises base :=
  let premises := HostPromise.premisesFor promises
  match denseWorld? link base promises with
  | some ⟨world, admitted⟩ => .dense world admitted
  | none =>
    let world := premises.startupWorld base
    -- Transporting a link changes the display, never the linked heap.
    .ordinary do
      let ⟨evidence⟩ ← HostPromise.admitStartup (premises.satisfied_startupWorld base)
        (link.forWorld world []).ready promises
      return ⟨evidence.admitted⟩

/-- Project the selected diagnostic world and its admission result. -/
def ReferenceRun.select {p : Program} (link : CheckedLink p World.probe []) (promises : List HostPromise)
    (base : World) : (w : World) × Except String (PLift (HostPromise.Worlds promises w)) :=
  match ReferenceRun.selection link promises base with
  | .dense world admitted => ⟨world, .ok ⟨admitted⟩⟩
  | .ordinary admitted => ⟨(HostPromise.premisesFor promises).startupWorld base, admitted⟩

/-- A bounded reference run also retains its concrete completion for the
ordinary startup world. The option is empty when selection used a different
world, or when the run did not finish normally. -/
structure ReferenceRunResult {p : Program} (link : CheckedLink p World.probe [])
    (promises : List HostPromise) (base : World) (display : Display) (fuel : Nat) where
  run : ReferenceRun promises p display (ReferenceRun.select link promises base).1 fuel
  startupExecution : Option (ReferenceExecution promises p display
    ((HostPromise.premisesFor promises).startupWorld base) fuel)
  ordinary : startupExecution.isSome = true →
    (ReferenceRun.select link promises base).1 = (HostPromise.premisesFor promises).startupWorld base

private def ReferenceRun.inWorld {p : Program} (link : CheckedLink p World.probe [])
    (promises : List HostPromise) (world : World)
    (selected : Except String (PLift (HostPromise.Worlds promises world))) (display : Display := []) :
    ReferenceRun promises p display world referenceFuel ×
      Option (ReferenceExecution promises p display world referenceFuel) := Id.run do
  let linked := link.forWorld world display
  let units := unitsOf linked.linked
  let positions := units.zipIdx.foldl (fun m (u, i) => m.insert u.id i) {}
  let result (ending : Ending) (certificate : Except String (PLift (StartupCompletes promises p display world referenceFuel))) :
      ReferenceRun promises p display world referenceFuel := { ending, positions, units := units.length, certificate }
  let failed (stop : Stop) := (result (.drain stop) (.error s!"reference job drain stopped: {stop.report.2}"), none)
  match traceStartup linked referenceFuel with
  | .normal count final completed =>
    match selected with
    | .error why => return (result .normal (.error why), none)
    | .ok ⟨admitted⟩ =>
      let execution : ReferenceExecution promises p display world referenceFuel :=
        ⟨admitted, count, final, completed⟩
      return (result .normal (.ok ⟨⟨admitted, final, completed⟩⟩), some execution)
  | .drain (.unknown why) => failed (.unknown why)
  | .drain .fuel => failed .fuel
  | .drain (.violated promise) => failed (.violated promise)
  | .drain (.threw _) => failed (.engineError "uncaught job exception")
  | .stopped position unit reason =>
    let stopped (stop : Stop) := result (.stopped stop unit.id position)
      (.error s!"reference startup stopped at schedule position {position}: {stop.report.2}")
    return (match reason with
      | .threw (.error _ message) => stopped (.engineError message)
      | .threw _ => result (.threw unit.id position) (.error s!"reference startup threw at schedule position {position}")
      | .unknown why => stopped (.unknown why)
      | .fuel => stopped .fuel
      | .violated promise => stopped (.violated promise), none)

/-- Run once and keep the concrete result only when selection used the
ordinary startup world. A dense-spread sealed world remains separate. -/
def ReferenceRun.ofWithExecution {p : Program} (link : CheckedLink p World.probe [])
    (promises : List HostPromise) (base : World := referenceWorld promises) (display : Display := []) :
    ReferenceRunResult link promises base display referenceFuel := Id.run do
  match selected : ReferenceRun.selection link promises base with
  | .dense world admitted =>
    let (run, _) := inWorld link promises world (.ok ⟨admitted⟩) display
    have selectedWorld : (select link promises base).1 = world := by
      simp [ReferenceRun.select, selected]
    return ⟨selectedWorld ▸ run, none, by simp⟩
  | .ordinary admitted =>
    let premises := HostPromise.premisesFor promises
    let world := premises.startupWorld base
    let (run, execution) := inWorld link promises world admitted display
    have selectedWorld : (select link promises base).1 = world := by
      simp [ReferenceRun.select, selected, world, premises]
    return ⟨selectedWorld ▸ run, execution, fun _ => selectedWorld⟩

/-- Run the linked units of `link` in the reference world, unit by unit. A
completed diagnostic run supplies a certificate only if its world is admitted. -/
def ReferenceRun.of {p : Program} (link : CheckedLink p World.probe []) (promises : List HostPromise)
    (base : World := referenceWorld promises) (display : Display := []) :
    ReferenceRun promises p display (select link promises base).1 referenceFuel :=
  (ofWithExecution link promises base display).run

/-- `ReferenceRun.of` on a dedicated thread, given up after `budgetMs`
milliseconds. Fuel bounds machine steps, but the cost of a step varies
and nested calls and subsequent units run with their own bounds.
A run given up keeps computing until the process exits (`main` exits
explicitly). The verdict then depends on timing only for runs near the budget. -/
def ReferenceRun.boundedWithExecution {p : Program} (link : CheckedLink p World.probe []) (budgetMs : UInt32)
    (promises : List HostPromise) (base : World := referenceWorld promises) (display : Display := []) :
    IO (ReferenceRunResult link promises base display referenceFuel) := do
  let run := Task.spawn (prio := .dedicated) fun _ => some (ofWithExecution link promises base display)
  let timer ← IO.asTask (prio := .dedicated) (IO.sleep budgetMs)
  match ← IO.waitAny [run, timer.map fun _ => none] with
  | some finished => return finished
  | none =>
    let units := unitsOf link.linked
    return { run := { ending := .budget
                      positions := units.zipIdx.foldl (fun m (u, i) => m.insert u.id i) {}
                      units := units.length
                      certificate := .error "reference startup exceeded its wall-clock budget" }
             startupExecution := none
             ordinary := by simp }

/-- `ReferenceRun.of` on a dedicated thread, given up after `budgetMs`.
The compatibility wrapper discards the optional concrete completion. -/
def ReferenceRun.bounded {p : Program} (link : CheckedLink p World.probe []) (budgetMs : UInt32)
    (promises : List HostPromise) (base : World := referenceWorld promises) (display : Display := []) :
    IO (ReferenceRun promises p display (select link promises base).1 referenceFuel) := do
  return (← boundedWithExecution link budgetMs promises base display).run

/-- How much of a move the reference run covers. -/
inductive Coverage where
  /-- An import-only check has no moved units to classify. -/
  | notApplicable
  /-- All selected units ran. The job drain can still fail. -/
  | covered
  /-- Every moved unit completes before the stop. -/
  | before
  /-- No moved unit completes before the stop. -/
  | after
  | straddles
  /-- A position is missing or the run exceeded its budget. -/
  | unknown

def Coverage.label : Coverage → String
  | .notApplicable => "not-applicable"
  | .covered => "covered"
  | .before => "before-stop"
  | .after => "after-stop"
  | .straddles => "straddles-stop"
  | .unknown => "unknown"

/-- Missing evidence for even one selected unit precludes a coverage claim. -/
def Coverage.classify (ending : Ending) (positions : Std.HashMap Nat Nat) (ids : List Nat) : Coverage :=
  if ids.isEmpty then .notApplicable else
  match ids.mapM positions.get? with
  | none => .unknown
  | some found =>
    match ending with
    | .stopped _ _ stop | .threw _ stop =>
      if found.all (· < stop) then .before
      else if found.all (· ≥ stop) then .after
      else .straddles
    | .budget => .unknown
    | .normal | .drain _ => .covered

def ReferenceRun.coverage (run : ReferenceRun promises original display w fuel) (ids : List Nat) : Coverage :=
  Coverage.classify run.ending run.positions ids

private theorem Coverage.classify_covered {ending positions ids} :
    classify ending positions ids = .covered ↔
      ids ≠ [] ∧ (ids.mapM positions.get?).isSome ∧ (ending = .normal ∨ ∃ stop, ending = .drain stop) := by
  by_cases empty : ids = []
  · simp [classify, empty]
  cases found : ids.mapM positions.get? <;> cases ending <;> simp [classify, empty, found]
  all_goals (repeat' split) <;> simp

private theorem ReferenceRun.inWorld_covered {p ps w v d} (link : CheckedLink p World.probe [])
    (selected : Except String (PLift (HostPromise.Worlds ps w))) (world : v = w) (ids : List Nat) :
    let run : ReferenceRun ps p d v referenceFuel := world ▸ (inWorld link ps w selected d).1
    run.coverage ids = .covered ↔
      ids ≠ [] ∧ (ids.mapM run.positions.get?).isSome ∧
        ∃ paused, beforeJobs v d referenceFuel p = .ok () paused := by
  subst v
  dsimp only
  rw [coverage, Coverage.classify_covered, traceStartup_units_iff (link.forWorld w d)]
  refine and_congr_right fun _ => and_congr_right fun _ => ?_
  cases hit : traceStartup (link.forWorld w d) referenceFuel with
  | normal => cases selected <;> simp [inWorld, hit]
  | drain reason => cases reason <;> simp [inWorld, hit, Id.run]
  | stopped position unit reason =>
    cases reason <;> simp [inWorld, hit]
    split <;> simp

/-- The actual reference diagnostic reports coverage exactly for a
nonempty selection of known units after successful module evaluation in
the selected world. Admission and the drain remain separate obligations. -/
theorem ReferenceRun.covered_iff {p} (link : CheckedLink p World.probe []) (ps : List HostPromise)
    (base : World) (d : Display) (ids : List Nat) :
    let run := ReferenceRun.of link ps base d
    run.coverage ids = .covered ↔
      ids ≠ [] ∧ (ids.mapM run.positions.get?).isSome ∧
        ∃ paused, beforeJobs (select link ps base).1 d referenceFuel p = .ok () paused := by
  unfold ReferenceRun.of ofWithExecution
  split
  · rename_i w admitted chosen
    exact inWorld_covered (d := d) (ps := ps) (w := w) (v := (select link ps base).1)
      link (.ok ⟨admitted⟩) (by simp [select, chosen]) ids
  · rename_i admitted chosen
    exact inWorld_covered (d := d) (v := (select link ps base).1) link admitted
      (by simp [select, chosen]) ids

private def unansweredRefJson : HostRef → Lean.Json
  | .binding name => .mkObj [("kind", .str "binding"), ("name", .str name)]
  | .property receiver key =>
    .mkObj [("kind", .str "property"), ("receiver", .str receiver), ("key", .str key)]
  | .importMeta key => .mkObj [("kind", .str "import-meta"), ("key", .str key)]

/-- Location in the input, independent of the unit's position in the linked schedule. -/
structure ReferenceLocation where
  module : String
  ordinal : Nat
  range : Option (Nat × Nat)

/-- The verdict's `reference` field. -/
def ReferenceRun.toJson (run : ReferenceRun promises original display w fuel) (locate : Nat → Option ReferenceLocation)
    (world : String := "reference") : Lean.Json :=
  let common : List (String × Lean.Json) :=
    [("world", .str world), ("units", Lean.toJson run.units)]
  let place (unit position : Nat) : List (String × Lean.Json) :=
    [("position", Lean.toJson position)] ++
      match locate unit with
      | some loc => [("module", .str loc.module), ("ordinal", Lean.toJson loc.ordinal)] ++
          loc.range.toList.map fun pair => ("range", Lean.toJson pair)
      | none => []
  let stopped (stop : Stop) : List (String × Lean.Json) :=
    let (cause, reason) := stop.report
    let detail := match stop with
      | .unknown (.unansweredHostRef ref) => [("unansweredHostRef", unansweredRefJson ref)]
      | _ => []
    [("end", .str "stopped"), ("cause", .str cause), ("reason", .str reason)] ++ detail
  let fields : List (String × Lean.Json) := match run.ending with
    | .normal => [("end", .str "normal")]
    | .threw unit position => [("end", .str "threw")] ++ place unit position
    | .drain stop => stopped stop ++ [("phase", .str "jobs")]
    | .budget => [("end", .str "budget")]
    | .stopped stop unit position => stopped stop ++ place unit position
  Lean.Json.mkObj (common ++ fields)

end EsmSplit.Approaches.Operations

end
