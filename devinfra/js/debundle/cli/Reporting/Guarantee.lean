module

public import Cli.Reporting.Refusal
public import Checker.Graph.HostUse
public import Checker.Graph.Layout
public import Checker.Startup.Reference
public import CoreJS.HostContract.Promise

public section

open Debundle.Request Debundle.Checker

namespace Debundle.Cli

open Lean (Json)

def verdict (status : String) (fields : List (String × Json)) : Json :=
  Json.mkObj (("status", .str status) :: fields)

/-- The moves covered by each accepted authored layout check. -/
def movedLayouts (accepted : List (Nat × Layout)) : List (Nat × List MoveOperation) :=
  accepted.map fun (n, layout) => (n, layout.moves)

/-- An accepted move or batch, and how much of it the reference run covers. -/
structure Proved where
  operation : Nat
  coverage : Coverage

def Proved.toJson (p : Proved) : Json :=
  Json.mkObj [("operation", Lean.toJson p.operation), ("coverage", .str p.coverage.label)]

/-- The verdict's guarantee report: each accepted move or batch, and the reference run. -/
structure Report where
  proved : List Proved
  reference : Option Json := none
  entry : String
  /-- Whether the comparison relies on a host promise. -/
  promised : Bool
  hostEntries : List HostEntry
  startupBlocker : Option String := none

/-- Classify each layout's moved units against the reference run; `ids` gives a move's linked unit ids. -/
def coverageOf {ps original display w fuel} (run : ReferenceRun ps original display w fuel)
    (ids : MoveOperation → List Nat) (moves : List MoveOperation) : Coverage :=
  let linked := moves.flatMap ids
  if linked.length == (moves.map (·.units.length)).sum then run.coverage linked else .unknown

/-- A refusal: the check's number (from 1), its request, why it was refused
and, for a batch, the implicated moves. -/
def refusalJson (refused : LogRefusal) (request : Json) : Json :=
  Json.mkObj ([("operation", Lean.toJson refused.operation), ("request", request)] ++ refused.refusal.fields)

def _root_.Debundle.Checker.HostEntry.toJson (e : HostEntry) : Json :=
  Json.mkObj [("key", .str e.key), ("entry", .str e.entry), ("used", .bool e.used)]

/-- The verdict field listing every host promise in force: the given ones and what they imply. -/
def hostPromisesJson (a : CoreJS.HostPromises) : Json :=
  .arr (a.entries.map fun (p, impliedBy) =>
    Json.mkObj [("id", .str p.id), ("text", .str p.text),
      ("impliedBy", match impliedBy with | some id => .str id | none => .null)]).toArray

end Debundle.Cli

end
