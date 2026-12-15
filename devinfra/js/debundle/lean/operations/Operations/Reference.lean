module

import Operations.UnitTrace
public import EsmSplit.CoreJS.HostPromise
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
  let base := ECMAScriptStartup.world {errorRealm} (allowCompilation && isolated)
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
  HostPromise.Worlds promises world ∧ ∃ final, runProgram world display fuel original = .ok () final

structure ReferenceRun (promises : List HostPromise) (original : Program) (display : Display)
    (world : World) (fuel : Nat) where
  ending : Ending
  /-- The schedule position of each linked unit. -/
  positions : Std.HashMap Nat Nat
  units : Nat
  certificate : Except String (PLift (StartupCompletes promises original display world fuel))

@[expose]
def referenceFuel : Nat :=
  100000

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

/-- Select the diagnostic world together with its own admission result.
The closed dense-spread case uses the sealed world, not the fallback. -/
def ReferenceRun.select {p : Program} (link : CheckedLink p World.probe []) (promises : List HostPromise)
    (base : World) : (w : World) × Except String (PLift (HostPromise.Worlds promises w)) :=
  let premises := HostPromise.premisesFor promises
  match denseWorld? link base promises with
  | some ⟨w, hw⟩ => ⟨w, .ok ⟨hw⟩⟩
  | none => ⟨premises.specialize base, HostPromise.admitObservations (premises.satisfied_specialize base) promises⟩

/-- Run the linked units of `link` in the reference world, unit by unit. A
completed diagnostic run supplies a certificate only if its world is admitted. -/
def ReferenceRun.of {p : Program} (link : CheckedLink p World.probe []) (promises : List HostPromise)
    (base : World := referenceWorld promises) (display : Display := []) :
    ReferenceRun promises p display (select link promises base).1 referenceFuel :=
  let selected := select link promises base
  let world := selected.1
  let linked := link.forWorld world display
  let units := unitsOf linked.linked
  let positions := units.zipIdx.foldl (fun m (u, i) => m.insert u.id i) {}
  let result (ending : Ending) (certificate : Except String (PLift (StartupCompletes promises p display world referenceFuel))) :
      ReferenceRun promises p display world referenceFuel := { ending, positions, units := units.length, certificate }
  match trace : traceUnits referenceFuel 0 units linked.ready with
  | .normal _ final =>
    result .normal do
      let ⟨admitted⟩ ← selected.2
      return ⟨⟨admitted, final, traceProgram_normal linked trace⟩⟩
  | .stopped position _ unit reason =>
    let stopped (stop : Stop) := result (.stopped stop unit.id position)
      (.error s!"reference startup stopped at schedule position {position}: {stop.report.2}")
    match reason with
    | .threw (.error _ message) => stopped (.engineError message)
    | .threw _ => result (.threw unit.id position) (.error s!"reference startup threw at schedule position {position}")
    | .unknown why => stopped (.unknown why)
    | .fuel => stopped .fuel
    | .violated promise => stopped (.violated promise)

/-- `ReferenceRun.of` on a dedicated thread, given up after `budgetMs`
milliseconds. Fuel bounds each loop's turns and the call depth, but not the
total work of nested finite loops (a 1000 × 1000 nest takes about 10 s), so
the wall-clock budget keeps an initialization-time loop from hanging the CLI.
A run given up keeps computing until the process exits (`main` exits
explicitly). The verdict then depends on timing only for runs near the budget. -/
def ReferenceRun.bounded {p : Program} (link : CheckedLink p World.probe []) (budgetMs : UInt32)
    (promises : List HostPromise) (base : World := referenceWorld promises) (display : Display := []) :
    IO (ReferenceRun promises p display (select link promises base).1 referenceFuel) := do
  let run := Task.spawn (prio := .dedicated) fun _ => some (ReferenceRun.of link promises base display)
  let timer ← IO.asTask (prio := .dedicated) (IO.sleep budgetMs)
  match ← IO.waitAny [run, timer.map fun _ => none] with
  | some finished => return finished
  | none =>
    let units := unitsOf link.linked
    return { ending := .budget
             positions := units.zipIdx.foldl (fun m (u, i) => m.insert u.id i) {}
             units := units.length
             certificate := .error "reference startup exceeded its wall-clock budget" }

/-- How much of a move the reference run covers. -/
inductive Coverage where
  /-- The run did not stop. -/
  | covered
  /-- Every moved unit completes before the stop. -/
  | before
  /-- No moved unit completes before the stop. -/
  | after
  | straddles
  /-- The run exceeded its budget: where it stops is not known. -/
  | unknown

def Coverage.label : Coverage → String
  | .covered => "covered"
  | .before => "before-stop"
  | .after => "after-stop"
  | .straddles => "straddles-stop"
  | .unknown => "unknown"

/-- Classify the moved linked units `ids`. -/
def ReferenceRun.coverage (run : ReferenceRun promises original display w fuel) (ids : List Nat) : Coverage :=
  match run.ending with
  | .stopped _ _ stop | .threw _ stop =>
    let positions := ids.filterMap run.positions.get?
    if positions.all (· < stop) then .before
    else if positions.all (· ≥ stop) then .after
    else .straddles
  | .budget => .unknown
  | _ => .covered

private def unansweredRefJson : HostRef → Lean.Json
  | .binding name => .mkObj [("kind", .str "binding"), ("name", .str name)]
  | .property receiver key =>
    .mkObj [("kind", .str "property"), ("receiver", .str receiver), ("key", .str key)]
  | .importMeta key => .mkObj [("kind", .str "import-meta"), ("key", .str key)]

/-- The verdict's `reference` field. `locate` names a linked unit's module and ordinal. -/
def ReferenceRun.toJson (run : ReferenceRun promises original display w fuel) (locate : Nat → Option (String × Nat))
    (world : String := "reference") : Lean.Json :=
  let common : List (String × Lean.Json) :=
    [("world", .str world), ("units", Lean.toJson run.units)]
  let place (unit position : Nat) : List (String × Lean.Json) :=
    [("position", Lean.toJson position)] ++
      match locate unit with
      | some (module, ordinal) => [("module", .str module), ("ordinal", Lean.toJson ordinal)]
      | none => []
  let fields : List (String × Lean.Json) := match run.ending with
    | .normal => [("end", .str "normal")]
    | .threw unit position => [("end", .str "threw")] ++ place unit position
    | .budget => [("end", .str "budget")]
    | .stopped stop unit position =>
      let (cause, reason) := stop.report
      let detail := match stop with
        | .unknown (.unansweredHostRef ref) => [("unansweredHostRef", unansweredRefJson ref)]
        | _ => []
      [("end", .str "stopped"), ("cause", .str cause), ("reason", .str reason)] ++ detail ++ place unit position
  Lean.Json.mkObj (common ++ fields)

end EsmSplit.Approaches.Operations

end
