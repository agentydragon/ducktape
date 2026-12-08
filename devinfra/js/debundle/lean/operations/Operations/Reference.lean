import EsmSplit.CoreJS.HostPromise
import EsmSplit.CoreJS.LinkWorld
import Lean.Data.Json

/-! Where a run of the original stops, in one concrete world, to report how
much of each accepted move the guarantee covers. A move's guarantee says
nothing about effects after the source stops (`StopEquivalent`), so a moved
unit that runs after this world's stop has no modeled behavior in this world.
This run is a report, not part of any proof. -/

namespace EsmSplit.Approaches.Operations

open CoreJS
open CoreJS.LinkedBehavior (CheckedLink linkState)

/-- The global bindings the reference world answers, with the identities
CoreJS gives those intrinsics (`hostMember`, `hostNamespaces`). -/
def referenceIntrinsics : List (String × String) :=
  [("Symbol", "%Symbol%"), ("Array", "%Array%"), ("Object", "%Object%"),
    ("Math", "Math"), ("Number", "Number"), ("String", "String")]

/-- The reference world gives only answers a browser whose intrinsics are
unreplaced gives too: the intrinsic bindings above, and members of an
intrinsic as `receiver.key`. It declines every other request: other host
bindings and properties, host function calls, `typeof` of a host name, and
opaque code, which includes every stand-in module. So, under the stand-in
premise's reading (i), its run is a prefix of such a browser's run: it stops at
or before the browser's first stop. A stop on a declined request may continue in
another world; a stop the evaluator makes on its own happens in the browser too. -/
def referenceWorld : World where
  σ := Unit
  init := ()
  step := fun fn _ _ st => (.unknown s!"host function {fn}", st)
  globalTypeof := fun name st => some (.unknown s!"typeof {name}", st)
  hostRef := fun
    | .binding n, st => (referenceIntrinsics.lookup n).map fun identity => (.identity identity, st)
    | .property receiver key, st =>
      do
        let path ← receiver.dropPrefix? "%"
        let path ← path.dropSuffix? "%"
        guard (["Array", "Object", "Symbol"].contains ((path.toString.splitOn ".").headD ""))
        return (.identity (IntrinsicName.ofPath s!"{path}.{key}"), st)
    | .importMeta _, _ => none
  talk := fun
    | .host fn _ _ false, st => (.unknown s!"host function {fn}", st)
    | .host fn _ _ true, st => (.unknown s!"host constructor {fn}", st)
    | _, st => (.unknown "opaque code", st)

inductive Stop where
  /-- The evaluator reached unsupported code or the reference world declined a request. -/
  | unknown (reason : UnknownReason)
  /-- The unit exceeded the evaluation bound. -/
  | fuel
  /-- The unit modified an object the world seals (`World.sealed`). -/
  | violated (promise : String)

inductive Ending where
  | normal
  | threw
  /-- `unit` stopped at schedule `position`. -/
  | stopped (stop : Stop) (unit position : Nat)
  /-- The run did not finish within the wall-clock budget. -/
  | budget

structure ReferenceRun where
  ending : Ending
  /-- The schedule position of each linked unit. -/
  positions : Std.HashMap Nat Nat
  units : Nat

def referenceFuel : Nat :=
  100000

/-- Run the linked units of `link` in the reference world, unit by unit. -/
def ReferenceRun.of {p : Program} (link : CheckedLink p World.probe []) (promises : List HostPromise) : ReferenceRun :=
  let world := (HostPromise.premisesFor promises).specialize referenceWorld
  let units := unitsOf link.linked
  let positions := units.zipIdx.foldl (fun m (u, i) => m.insert u.id i) {}
  let rec go (s : State world) : List (LinkedUnit × Nat) → Ending
    | [] => .normal
    | ((id, stmt, env), i) :: rest =>
      match runUnit referenceFuel env id stmt s with
      | .ok _ t => go t rest
      | .throw _ _ => .threw
      | .unknown reason _ => .stopped (.unknown reason) id i
      | .fuel => .stopped .fuel id i
      | .violated promise => .stopped (.violated promise) id i
  { ending := go (linkState world [] link.ready) units.zipIdx, positions, units := units.length }

/-- `ReferenceRun.of` on a dedicated thread, given up after `budgetMs`
milliseconds. Fuel bounds each loop's turns and the call depth, but not the
total work of nested finite loops (a 1000 × 1000 nest takes about 10 s), so
the wall-clock budget keeps an initialization-time loop from hanging the CLI.
A run given up keeps computing until the process exits (`main` exits
explicitly). The verdict then depends on timing only for runs near the budget. -/
def ReferenceRun.bounded {p : Program} (link : CheckedLink p World.probe []) (budgetMs : Nat)
    (promises : List HostPromise) : IO ReferenceRun := do
  let run := Task.spawn (prio := .dedicated) fun _ => some (ReferenceRun.of link promises)
  let timer ← IO.asTask (prio := .dedicated) (IO.sleep budgetMs.toUInt32)
  match ← IO.waitAny [run, timer.map fun _ => none] with
  | some finished => return finished
  | none =>
    let units := unitsOf link.linked
    return { ending := .budget
             positions := units.zipIdx.foldl (fun m (u, i) => m.insert u.id i) {}
             units := units.length }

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
def ReferenceRun.coverage (run : ReferenceRun) (ids : List Nat) : Coverage :=
  match run.ending with
  | .stopped _ _ stop =>
    let positions := ids.filterMap run.positions.get?
    if positions.all (· < stop) then .before
    else if positions.all (· ≥ stop) then .after
    else .straddles
  | .budget => .unknown
  | _ => .covered

/-- The verdict's `reference` field. `locate` names a linked unit's module and ordinal. -/
def ReferenceRun.toJson (run : ReferenceRun) (locate : Nat → Option (String × Nat)) : Lean.Json :=
  let common : List (String × Lean.Json) :=
    [("world", .str "reference"), ("units", Lean.toJson run.units)]
  let fields : List (String × Lean.Json) := match run.ending with
    | .normal => [("end", .str "normal")]
    | .threw => [("end", .str "threw")]
    | .budget => [("end", .str "budget")]
    | .stopped stop unit position =>
      let (cause, reason) : String × String := match stop with
        | .unknown reason =>
          let cause := match reason with
            | .world _ | .unansweredHostRef _ => "reference-world"
            | .model _ => "model"
          (cause, reason.message)
        | .fuel => ("fuel", "the evaluation bound ran out")
        | .violated promise => ("promise-violated", promise)
      let place := match locate unit with
        | some (module, ordinal) => [("module", .str module), ("ordinal", Lean.toJson ordinal)]
        | none => []
      [("end", .str "stopped"), ("cause", .str cause), ("reason", .str reason), ("position", Lean.toJson position)] ++
        place
  Lean.Json.mkObj (common ++ fields)

end EsmSplit.Approaches.Operations
