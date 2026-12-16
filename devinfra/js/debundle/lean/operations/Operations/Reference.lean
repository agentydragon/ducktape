module

public import Operations.UnitTrace
public import Operations.MachineCheckpoint
public import EsmSplit.CoreJS.HostAdmission
public import EsmSplit.CoreJS.LinkWorld
import EsmSplit.CoreJS.PrefixProjection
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
  HostPromise.Worlds promises world ∧ ∃ final, Machine.runProgram true world display fuel original = .ok () final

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
  completed : Machine.runProgram true world display fuel original = .ok () final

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
The linked descriptor check is part of denseDepth?; the trace must still
complete normally in this very world. Never override another seal. -/
private def denseWorld? {p : Program} (link : CheckedLink p World.probe []) (base : World) :
    (ps : List HostPromise) → Option { w : World // HostPromise.Worlds ps w }
  | [.nativeArrayIteration] =>
    let units := unitsOf link.linked
    if base.sealed.isEmpty &&
        (PrefixProjection.denseDepth? [.nativeArrayIteration] link.ready units).isSome then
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

/-- One scheduled machine step, with the unit's allocation region. -/
private def machineUnit (fuel : Nat) (u : LinkedUnit) : M w Flow :=
  inRegion u.id (Machine.execStmt true fuel u.env u.stmt)

/-- Trace the actual suspending steps. Stop before draining so that failures
of queued jobs do not get attributed to the last synchronous unit. -/
def machineTrace (fuel count : Nat) (units : List LinkedUnit) (s : State w) : GraphTrace w :=
  traceWith (machineUnit fuel) count units s

/-- Site checks can refuse or record receipts but cannot change a machine step.
A successful replay proves the exact pre-drain trace, including abrupt exits. -/
def replayUnits {α : Type} (fuel : Nat)
    (check : LinkedUnit → State w → Except String (Option α))
    (count : Nat) (units : List LinkedUnit) (s : State w) (sites : Array (Nat × α)) :
    Except String ((r : GraphTrace w) ×' Array (Nat × α) × PLift (machineTrace fuel count units s = r)) := do
  match us : units with
  | [] => return ⟨.normal count s, sites, ⟨by simp [us, machineTrace, traceWith]⟩⟩
  | u :: rest =>
    let site ← check u s
    let sites := site.elim sites (fun a => sites.push (count, a))
    match step : machineUnit fuel u s with
    | .ok _ t =>
      let ⟨out, receipts, ⟨done⟩⟩ ← replayUnits fuel check (count + 1) rest t sites
      return ⟨out, receipts, ⟨by simpa only [us, machineTrace, traceWith, step] using done⟩⟩
    | .unknown why t => return ⟨.stopped count t u (.unknown why), sites, ⟨by simp [us, machineTrace, traceWith, step]⟩⟩
    | .throw v t => return ⟨.stopped count t u (.threw v), sites, ⟨by simp [us, machineTrace, traceWith, step]⟩⟩
    | .fuel => return ⟨.stopped count s u .fuel, sites, ⟨by simp [us, machineTrace, traceWith, step]⟩⟩
    | .violated why => return ⟨.stopped count s u (.violated why), sites, ⟨by simp [us, machineTrace, traceWith, step]⟩⟩

theorem machineTrace_bind {w : World} (fuel start : Nat) (units : List LinkedUnit) (s : State w)
    (next : M w Unit) :
    (machineTrace fuel start units s).thenRun next =
      (Machine.runUnits true fuel units >>= fun _ => next) s := by
  exact traceWith_bind (machineUnit fuel) (Machine.runUnits true fuel) rfl
    (by rintro ⟨id, stmt, env⟩ rest; rfl) start units s next

theorem machineTrace_normal {w fuel start units s count final}
    (h : machineTrace (w := w) fuel start units s = .normal count final) :
    Machine.runUnits true fuel units s = .ok () final := by
  have same := machineTrace_bind fuel start units s (pure ())
  rw [h] at same
  change Res.ok () final = (Machine.runUnits true fuel units >>= pure) s at same
  rw [bind_pure] at same
  exact same.symm

theorem machineTrace_beforeJobs {p w d} (l : CheckedLink p w d) (fuel : Nat) :
    (machineTrace fuel 0 (unitsOf l.linked) l.ready).thenRun (pure ()) =
      beforeJobs w d fuel p := by
  rw [machineTrace_bind]
  change (Machine.runUnits true fuel (unitsOf l.linked) >>= pure) l.ready = _
  rw [bind_pure]
  simp only [beforeJobs, M.bind_apply, l.equation]

/-- Only a normal checkpoint accounts for every linked unit. This is
before the FIFO drain, which can itself throw or stop. -/
theorem machineTrace_completed {p w d fuel final} (l : CheckedLink p w d) :
    beforeJobs w d fuel p = .ok () final ↔
      machineTrace fuel 0 (unitsOf l.linked) l.ready = .normal (unitsOf l.linked).length final := by
  rw [← machineTrace_beforeJobs l, GraphTrace.normal_iff]
  constructor
  · rintro ⟨n, trace⟩
    simpa [traceWith_count trace] using trace
  · exact fun trace => ⟨_, trace⟩

/-- A throw during evaluation identifies a failing unit and retains its
state, including any jobs still pending. A linking failure has no trace. -/
theorem machineTrace_threw {p w d fuel value final} (l : CheckedLink p w d) :
    beforeJobs w d fuel p = .throw value final ↔
      ∃ n unit, machineTrace fuel 0 (unitsOf l.linked) l.ready = .stopped n final unit (.threw value) := by
  rw [← machineTrace_beforeJobs l, GraphTrace.throw_iff]

/-- A job is a separate execution phase. A stop there has no failing
module unit, even when that unit registered the suspended activation. -/
@[expose]
def GraphTrace.finish (trace : GraphTrace w) (fuel : Nat) : Res w Unit :=
  trace.thenRun (Machine.drainJobs fuel fuel)

/-- Recover the production result of the exact checked link, including the
remaining FIFO and all saved frames on an abrupt exit during the drain. -/
theorem machineTrace_program {p w d} (link : CheckedLink p w d) (fuel : Nat) :
    (machineTrace fuel 0 (unitsOf link.linked) link.ready).finish fuel =
      Machine.runProgram true w d fuel p := by
  rw [GraphTrace.finish, machineTrace_bind]
  simp only [Machine.runProgram, M.bind_apply, link.equation]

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
  match trace : machineTrace referenceFuel 0 units linked.ready with
  | .normal count paused =>
    match drain : (GraphTrace.normal count paused).finish referenceFuel with
    | .ok () final =>
      match selected with
      | .error why => return (result .normal (.error why), none)
      | .ok ⟨admitted⟩ =>
        let completed : Machine.runProgram true world display referenceFuel p = .ok () final := by
          rw [← machineTrace_program linked, trace]
          exact drain
        let execution : ReferenceExecution promises p display world referenceFuel :=
          ⟨admitted, count, final, completed⟩
        return (result .normal (.ok ⟨⟨admitted, final, completed⟩⟩), some execution)
    | .unknown why _ => failed (.unknown why)
    | .fuel => failed .fuel
    | .violated promise => failed (.violated promise)
    | .throw _ _ => failed (.engineError "uncaught job exception")
  | .stopped position _ unit reason =>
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
    return ⟨selectedWorld ▸ run, none⟩
  | .ordinary admitted =>
    let premises := HostPromise.premisesFor promises
    let world := premises.startupWorld base
    let (run, execution) := inWorld link promises world admitted display
    have selectedWorld : (select link promises base).1 = world := by
      simp [ReferenceRun.select, selected, world, premises]
    return ⟨selectedWorld ▸ run, execution⟩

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
             startupExecution := none }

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
  /-- The run did not stop. -/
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
