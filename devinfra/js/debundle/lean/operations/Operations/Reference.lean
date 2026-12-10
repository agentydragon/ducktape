module

public import EsmSplit.CoreJS.HostPromise
public import EsmSplit.CoreJS.LinkWorld
public import EsmSplit.CoreJS.Runtime.ECMAScript.TypedArrays.Operations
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
open CoreJS.LinkedBehavior (CheckedLink run_after_link)

/-- A concrete reference realm with little-endian integer typed arrays.
Specializing it with the selected promises supplies the ambient bindings. -/
def referenceWorld : World where
  σ := TypedArrays.Memory
  init := { littleEndian := true }
  hostRef := fun ref memory =>
    match ref with
    | .property receiver key => (TypedArrays.read memory receiver key).map (·, memory)
    | _ => none
  integerElement := fun backing index memory => TypedArrays.element memory backing index
  hostSet := TypedArrays.write
  step := fun fn _ _ st => (.unknown s!"host function {fn}", st)
  globalTypeof := fun name st => some (.unknown s!"typeof {name}", st)
  talk := fun message memory =>
    if let some result := TypedArrays.talk message memory then result else
    match message with
    | .host "%Object.getPrototypeOf%" _ args false => (.prim .getPrototypeOf args, memory)
    | .host "Function.prototype.call" fn args false =>
      (.call fn (args.headD (.prim .undef)) (args.drop 1), memory)
    | .value value => (.done value, memory)
    | .threw value => (.throw value, memory)
    | .host "%Object.defineProperty%" _ args false => (.prim .defineProperty args, memory)
    | .host fn _ _ false => (.unknown s!"host function {fn}", memory)
    | .host fn _ _ true => (.unknown s!"host constructor {fn}", memory)
    | _ => (.unknown "opaque code", memory)

inductive Stop where
  /-- The evaluator reached unsupported code or the reference world declined a request. -/
  | unknown (reason : UnknownReason)
  /-- The unit exceeded the evaluation bound. -/
  | fuel
  /-- The unit modified an object the world seals (`World.sealed`). -/
  | violated (promise : String)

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

/-- The actual linked original completes startup in a modeled world that
satisfies the promises used by the layout checker. -/
def StartupCompletes (promises : List HostPromise) (original : Program) : Prop :=
  ∃ (world : World) (fuel : Nat) (final : State world),
    HostPromise.Worlds promises world ∧ runProgram world [] fuel original = .ok () final

structure ReferenceRun (promises : List HostPromise) (original : Program) where
  ending : Ending
  /-- The schedule position of each linked unit. -/
  positions : Std.HashMap Nat Nat
  units : Nat
  certificate : Except String (PLift (StartupCompletes promises original))

def referenceFuel : Nat :=
  100000

/-- Like the ordinary evaluator, but records the unit on incomplete runs.
The proof that normal completion agrees with the evaluator is erased. -/
private def referenceTrace (w : World) (position : Nat) (units : List LinkedUnit) (s : State w) :
    (ending : Ending) ×' PLift (ending = .normal → ∃ final, runUnits referenceFuel units s = .ok () final) :=
  match units with
  | [] => ⟨.normal, ⟨fun _ => ⟨s, rfl⟩⟩⟩
  | (id, stmt, env) :: rest =>
    match step : runUnit referenceFuel env id stmt s with
    | .ok _ next =>
      let ⟨ending, ⟨complete⟩⟩ := referenceTrace w (position + 1) rest next
      ⟨ending, ⟨fun normal => by
        obtain ⟨final, run⟩ := complete normal
        exact ⟨final, by simpa only [runUnits, M.bind_apply, step] using run⟩⟩⟩
    | .throw _ _ => ⟨.threw id position, ⟨by intro h; cases h⟩⟩
    | .unknown why _ => ⟨.stopped (.unknown why) id position, ⟨by intro h; cases h⟩⟩
    | .fuel => ⟨.stopped .fuel id position, ⟨by intro h; cases h⟩⟩
    | .violated promise => ⟨.stopped (.violated promise) id position, ⟨by intro h; cases h⟩⟩

/-- Run the linked units of `link` in the reference world, unit by unit. A
completed diagnostic run supplies a certificate only if its world is admitted. -/
def ReferenceRun.of {p : Program} (link : CheckedLink p World.probe []) (promises : List HostPromise)
    (base : World := referenceWorld) : ReferenceRun promises p :=
  let premises := HostPromise.premisesFor promises
  let world := premises.specialize base
  let linked := link.forWorld world []
  let units := unitsOf linked.linked
  let positions := units.zipIdx.foldl (fun m (u, i) => m.insert u.id i) {}
  let ⟨ending, ⟨complete⟩⟩ := referenceTrace world 0 units linked.ready
  let certificate := match ending with
    | .normal => do
      let ⟨admitted⟩ ← HostPromise.admitObservations (premises.satisfied_specialize base) promises
      return ⟨by
        obtain ⟨final, run⟩ := complete rfl
        exact ⟨world, referenceFuel, final, admitted, (run_after_link referenceFuel linked).trans run⟩⟩
    | .threw _ position => .error s!"reference startup threw at schedule position {position}"
    | .stopped stop _ position => .error s!"reference startup stopped at schedule position {position}: {stop.report.2}"
    | .budget => .error "reference startup exceeded its wall-clock budget"
  { ending, positions, units := units.length, certificate }

/-- `ReferenceRun.of` on a dedicated thread, given up after `budgetMs`
milliseconds. Fuel bounds each loop's turns and the call depth, but not the
total work of nested finite loops (a 1000 × 1000 nest takes about 10 s), so
the wall-clock budget keeps an initialization-time loop from hanging the CLI.
A run given up keeps computing until the process exits (`main` exits
explicitly). The verdict then depends on timing only for runs near the budget. -/
def ReferenceRun.bounded {p : Program} (link : CheckedLink p World.probe []) (budgetMs : Nat)
    (promises : List HostPromise) (base : World := referenceWorld) : IO (ReferenceRun promises p) := do
  let run := Task.spawn (prio := .dedicated) fun _ => some (ReferenceRun.of link promises base)
  let timer ← IO.asTask (prio := .dedicated) (IO.sleep budgetMs.toUInt32)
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
def ReferenceRun.coverage (run : ReferenceRun promises original) (ids : List Nat) : Coverage :=
  match run.ending with
  | .stopped _ _ stop | .threw _ stop =>
    let positions := ids.filterMap run.positions.get?
    if positions.all (· < stop) then .before
    else if positions.all (· ≥ stop) then .after
    else .straddles
  | .budget => .unknown
  | _ => .covered

/-- The verdict's `reference` field. `locate` names a linked unit's module and ordinal. -/
def ReferenceRun.toJson (run : ReferenceRun promises original) (locate : Nat → Option (String × Nat))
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
      [("end", .str "stopped"), ("cause", .str cause), ("reason", .str reason)] ++ place unit position
  Lean.Json.mkObj (common ++ fields)

end EsmSplit.Approaches.Operations

end
