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

/-- Prefix of every answer the reference world declines with. -/
def referencePrefix : String :=
  "reference world: "

/-- The global bindings the reference world answers, with the identities
CoreJS gives those intrinsics (`hostMember`, `hostNamespaces`). -/
def referenceIntrinsics : List (String × String) :=
  [("Symbol", "intrinsic.Symbol"), ("Array", "intrinsic.Array"), ("Object", "intrinsic.Object"),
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
  step := fun fn _ _ st => (.unknown s!"{referencePrefix}host function {fn}", st)
  globalTypeof := fun name st => some (.unknown s!"{referencePrefix}typeof {name}", st)
  hostRef := fun
    | .binding n, st => (referenceIntrinsics.lookup n).map fun identity => (.identity identity, st)
    | .property receiver key, st =>
      if receiver.startsWith "intrinsic." then some (.identity s!"{receiver}.{key}", st) else none
  talk := fun _ st => (.unknown s!"{referencePrefix}opaque code", st)

/-- The evaluator's text for a host reference the world does not answer
(`readHostRef`): the reference world declined it. -/
def unansweredReference : String :=
  "unsupported host reference "

inductive Stop where
  /-- The evaluator reached code CoreJS does not define. -/
  | model (why : String)
  /-- The reference world declined a request. -/
  | declined (what : String)
  /-- The unit exceeded the evaluation bound. -/
  | fuel

inductive Ending where
  | normal
  | threw
  /-- `unit` stopped at schedule `position`. -/
  | stopped (stop : Stop) (unit position : Nat)

structure ReferenceRun where
  ending : Ending
  /-- The schedule position of each linked unit. -/
  positions : Std.HashMap Nat Nat
  units : Nat

def referenceFuel : Nat :=
  100000

/-- Run the linked units of `link` in the reference world, unit by unit. -/
def ReferenceRun.of {p : Program} (link : CheckedLink p World.probe []) : ReferenceRun :=
  let units := unitsOf link.linked
  let positions := units.zipIdx.foldl (fun m (u, i) => m.insert u.id i) {}
  let rec go (s : State referenceWorld) : List (LinkedUnit × Nat) → Ending
    | [] => .normal
    | ((id, stmt, env), i) :: rest =>
      match runUnit referenceFuel env id stmt s with
      | .ok _ t => go t rest
      | .throw _ _ => .threw
      | .unknown why _ =>
        let stop :=
          if why.startsWith referencePrefix then .declined s!"{why.drop referencePrefix.length}"
          else if why.startsWith unansweredReference then .declined why
          else .model why
        .stopped stop id i
      | .fuel => .stopped .fuel id i
  { ending := go (linkState referenceWorld [] link.ready) units.zipIdx, positions, units := units.length }

/-- How much of a move the reference run covers. -/
inductive Coverage where
  /-- The run did not stop. -/
  | covered
  /-- Every moved unit completes before the stop. -/
  | before
  /-- No moved unit completes before the stop. -/
  | after
  | straddles

def Coverage.label : Coverage → String
  | .covered => "covered"
  | .before => "before-stop"
  | .after => "after-stop"
  | .straddles => "straddles-stop"

/-- Classify the moved linked units `ids`. -/
def ReferenceRun.coverage (run : ReferenceRun) (ids : List Nat) : Coverage :=
  match run.ending with
  | .stopped _ _ stop =>
    let positions := ids.filterMap run.positions.get?
    if positions.all (· < stop) then .before
    else if positions.all (· ≥ stop) then .after
    else .straddles
  | _ => .covered

/-- The verdict's `reference` field. `locate` names a linked unit's module and ordinal. -/
def ReferenceRun.toJson (run : ReferenceRun) (locate : Nat → Option (String × Nat)) : Lean.Json :=
  let common : List (String × Lean.Json) :=
    [("world", .str "reference"), ("units", Lean.toJson run.units)]
  let fields : List (String × Lean.Json) := match run.ending with
    | .normal => [("end", .str "normal")]
    | .threw => [("end", .str "threw")]
    | .stopped stop unit position =>
      let (cause, reason) : String × String := match stop with
        | .model why => ("model", why)
        | .declined what => ("reference-world", what)
        | .fuel => ("fuel", "the evaluation bound ran out")
      let place := match locate unit with
        | some (module, ordinal) => [("module", .str module), ("ordinal", Lean.toJson ordinal)]
        | none => []
      [("end", .str "stopped"), ("cause", .str cause), ("reason", .str reason), ("position", Lean.toJson position)] ++
        place
  Lean.Json.mkObj (common ++ fields)

end EsmSplit.Approaches.Operations
