module

import Cli.Reporting.Refusal
public import Checker.Schedule.Report
public import Checker.Graph.Replay

public section

open Debundle.Request Debundle.Checker

namespace Debundle.Cli

open Lean (Json)
open CoreJS.LinkedBehavior (Strength)

def verdict (status : String) (fields : List (String × Json)) : Json :=
  Json.mkObj (("status", .str status) :: fields)

structure Report where
  strength : Strength
  route : String
  evidence : String
  entry : String
  allOutcomesFailure : Option AllOutcomesFailure := none

/-- A refusal: the operation's number (from 1), its request, why it was
refused and, for a batch, the implicated moves. -/
def refusalJson (refused : LogRefusal) (request : Json) : Json :=
  Json.mkObj ([("operation", Lean.toJson refused.operation), ("request", request)] ++ refused.refusal.fields)

end Debundle.Cli

end
