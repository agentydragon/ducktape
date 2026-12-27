module

import Checker.Startup.ExecutionBudget
import CoreJS.State.ResourceReport
public import Checker.Statement.Trace
public import CoreJS.HostContract.Admission
public import CoreJS.Modules.LinkWorld
public import CoreJS.Runtime.Web.Startup
public import Lean.Data.Json

public section

/-! Where a run of the original stops, in one concrete world, to report how
much of each accepted move the guarantee covers. A move's guarantee says
nothing about effects after the source stops (`StopEquivalent`), so a moved
unit that runs after this world's stop has no modeled behavior in this world.
A normal run in a world admitted by the selected promises can also certify
startup completion. -/

namespace Debundle.Checker

open CoreJS
open CoreJS.LinkedBehavior (CheckedLink)

/-- Stable binding observations do not imply HostEnsureCanCompileStrings.
Only a separately selected isolated reference world permits compilation. -/
def referenceWorld (promises : List HostPromise) (errorRealm : Option ErrorRealmSnapshot := none)
    (allowCompilation := false) : World :=
  let isolated := promises.contains .ecmascriptGlobal && promises.contains .ecmascript
  let realm := ECMAScriptStartup.world {errorRealm} (allowCompilation && isolated)
  if !isolated then realm else
    { realm with
      hostObject := fun name => if name == .embedder "globalThis" then some { identity := name } else realm.hostObject name
      absentRootKeys := HostPromise.globalAbsentRootKeys promises ++ realm.absentRootKeys }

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
      | .world _ | .unansweredHostRef _ | .unansweredTypeof _ => "reference_world"
      | .resource _ => "resource_limit"
      | .model _ => "model"
    (cause, reason.message)
  | .fuel => ("fuel", "the evaluation bound ran out")
  | .violated promise => ("promise_violated", promise)
  | .engineError message => ("engine_error", s!"uncaught engine error: {message}")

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

/-- The question about the host that stopped the run, if its world had no answer. -/
def Ending.unanswered? : Ending → Option UnknownReason
  | .stopped (.unknown why) .. | .drain (.unknown why) => some why
  | _ => none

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

/-- The concrete world of the reference run. -/
abbrev startupWorld (promises : List HostPromise) (base : World) : World :=
  (HostPromise.premisesFor promises).startupWorld base

/-- Run once. A normal end also returns the concrete final state if the promises admit the world. -/
def ReferenceRun.ofWithExecution {p : Program} (link : CheckedLink p World.probe [])
    (promises : List HostPromise) (base : World := referenceWorld promises) (display : Display := []) :
    ReferenceRun promises p display (startupWorld promises base) referenceFuel ×
      Option (ReferenceExecution promises p display (startupWorld promises base) referenceFuel) :=
  inWorld link promises _
    (HostPromise.admitObservations ((HostPromise.premisesFor promises).satisfied_startupWorld base) promises) display

/-- Run the linked units of `link` in the reference world, unit by unit. A
completed diagnostic run supplies a certificate only if its world is admitted. -/
def ReferenceRun.of {p : Program} (link : CheckedLink p World.probe []) (promises : List HostPromise)
    (base : World := referenceWorld promises) (display : Display := []) :
    ReferenceRun promises p display (startupWorld promises base) referenceFuel :=
  (ofWithExecution link promises base display).1

/-- `ReferenceRun.ofWithExecution` on a dedicated thread, given up after `budgetMs`
milliseconds. Fuel bounds machine steps, but the cost of a step varies
and nested calls and subsequent units run with their own bounds.
A run given up keeps computing until the process exits (`main` exits
explicitly). The verdict then depends on timing only for runs near the budget. -/
def ReferenceRun.bounded {p : Program} (link : CheckedLink p World.probe []) (budgetMs : UInt32)
    (promises : List HostPromise) (base : World := referenceWorld promises) (display : Display := []) :
    IO (ReferenceRun promises p display (startupWorld promises base) referenceFuel ×
      Option (ReferenceExecution promises p display (startupWorld promises base) referenceFuel)) := do
  match ← withinBudget budgetMs (fun _ => ofWithExecution link promises base display) with
  | some finished => return finished
  | none =>
    let units := unitsOf link.linked
    return ({ ending := .budget
              positions := units.zipIdx.foldl (fun m (u, i) => m.insert u.id i) {}
              units := units.length
              certificate := .error "reference startup exceeded its wall-clock budget" }, none)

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
  | .notApplicable => "not_applicable"
  | .covered => "covered"
  | .before => "before_stop"
  | .after => "after_stop"
  | .straddles => "straddles_stop"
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

/-- The actual reference diagnostic reports coverage exactly for a
nonempty selection of known units after successful module evaluation in
its world. Admission and the drain remain separate obligations. -/
theorem ReferenceRun.covered_iff {p} (link : CheckedLink p World.probe []) (ps : List HostPromise)
    (base : World) (d : Display) (ids : List Nat) :
    let run := ReferenceRun.of link ps base d
    run.coverage ids = .covered ↔
      ids ≠ [] ∧ (ids.mapM run.positions.get?).isSome ∧
        ∃ paused, beforeJobs (startupWorld ps base) d referenceFuel p = .ok () paused := by
  unfold ReferenceRun.of ofWithExecution
  generalize HostPromise.admitObservations _ ps = selected
  dsimp only
  rw [coverage, Coverage.classify_covered, traceStartup_units_iff (link.forWorld (startupWorld ps base) d)]
  refine and_congr_right fun _ => and_congr_right fun _ => ?_
  cases hit : traceStartup (link.forWorld (startupWorld ps base) d) referenceFuel with
  | normal => cases selected <;> simp [inWorld, hit]
  | drain reason => cases reason <;> simp [inWorld, hit, Id.run]
  | stopped position unit reason =>
    cases reason <;> simp [inWorld, hit]
    split <;> simp

private def unansweredRefJson : HostRef → Lean.Json
  | .binding name => .mkObj [("kind", .str "binding"), ("name", .str name)]
  | .property receiver key =>
    .mkObj [("kind", .str "property"), ("receiver", .str (toString receiver)), ("key", .str key)]
  | .importMeta key => .mkObj [("kind", .str "import_meta"), ("key", .str key)]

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
      | .unknown (.resource bound) => [("resource", bound.toJson)]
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

end Debundle.Checker

end
