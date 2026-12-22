module

import Cli.Reporting.Refusal
public import Checker.Reference
public import Checker.Graph.Replay
public import EsmSplit.CoreJS.Host.HostPromise

public section

open Debundle.Request Debundle.Checker

namespace Debundle.Cli

open Lean (Json)
open CoreJS.LinkedBehavior (Strength)

def verdict (status : String) (fields : List (String × Json)) : Json :=
  Json.mkObj (("status", .str status) :: fields)

/-- Pair the levels of the accepted operations with their numbers. -/
def numberLevels (accepted : List Nat) (levels : Array (Option Level)) : List (Nat × Level) :=
  (accepted.zip levels.toList).filterMap fun (n, level) => level.map (n, ·)

/-- What an accepted move or batch proved, and how much of it the reference run covers. -/
structure Proved where
  operation : Nat
  strength : Strength
  coverage : Coverage

def Proved.toJson (p : Proved) : Json :=
  Json.mkObj [("operation", Lean.toJson p.operation), ("level", .str p.strength.label),
    ("coverage", .str p.coverage.label)]

/-- The verdict's guarantee report: each accepted move or batch, and the reference run. -/
structure Report where
  strength : Strength
  proved : List Proved
  reference : Option Json
  route : String
  evidence : String
  entry : String
  startupBlocker : Option String := none
  allOutcomesFailure : Option AllOutcomesFailure := none

/-- Classify each level's moved units against the reference run; `ids` gives a move's linked unit ids. -/
def guaranteeReport {ps original display w fuel} (run : ReferenceRun ps original display w fuel)
    (strength : Strength) (locate : Nat → Option ReferenceLocation) (ids : MoveOperation → List Nat)
    (levels : List (Nat × Level)) (world route evidence : String) : Report :=
  { strength, route, evidence, entry := original.entry, proved := levels.map fun (operation, strength, moves) =>
      let linked := moves.flatMap ids
      let complete := linked.length == (moves.map (·.units.length)).sum
      { operation, strength, coverage := if complete then run.coverage linked else .unknown }
    reference := some (run.toJson locate world) }

/-- A refusal: the operation's number (from 1), its request, why it was
refused and, for a batch, the implicated moves. -/
def refusalJson (refused : LogRefusal) (request : Json) : Json :=
  Json.mkObj ([("operation", Lean.toJson refused.operation), ("request", request)] ++ refused.refusal.fields)

/-- The verdict field listing every host promise in force: the given ones and what they imply. -/
def hostPromisesJson (a : CoreJS.HostPromises) : Json :=
  .arr (a.entries.map fun (p, impliedBy) =>
    Json.mkObj [("id", .str p.id), ("text", .str p.text),
      ("impliedBy", match impliedBy with | some id => .str id | none => .null)]).toArray

end Debundle.Cli

end
