module

import CoreJS.State.ResourceReport
public import Checker.Refusal.Evidence
public import Lean.Data.Json

public section

/-! JSON rendering of a checked schedule's refusal. -/

namespace Debundle.Checker

open CoreJS

def ScheduleLocation.toJson (location : ScheduleLocation) : Lean.Json :=
  Lean.Json.mkObj <| [
    ("module", .str location.module),
    ("position", location.position.map Lean.toJson |>.getD .null)] ++
    location.range.toList.map fun pair => ("range", Lean.toJson pair)

def ScheduleUnit.toJson (unit : ScheduleUnit) : Lean.Json :=
  Lean.Json.mkObj [
    ("id", Lean.toJson unit.id),
    ("source", unit.source.toJson),
    ("candidate", unit.candidate.toJson)]

private def CandidateVisit.toJson (visit : CandidateVisit) : Lean.Json :=
  Lean.Json.mkObj [
    ("module", .str visit.module), ("position", Lean.toJson visit.position),
    ("firstImporter", Lean.toJson visit.firstImporter),
    ("requests", .arr (visit.requests.map fun (index, name) =>
      Lean.Json.mkObj [("index", Lean.toJson index), ("module", .str name)]).toArray)]

private def Relational.Stop.toJson (stop : Relational.Stop) : Lean.Json :=
  Lean.Json.mkObj <| ("unit", Lean.toJson stop.id) :: match stop.obstacle with
    | .unsummarized => [("obstacle", .str "unsummarized")]
    | .unknown why promised =>
      let probe := Lean.Json.mkObj [("hostPromises", .bool promised), ("reason", .str (toString why))]
      ("probe", probe) :: match why with
        | .resource bound => [("resource", bound.toJson)]
        | _ => []

/-- Statements are named by the `id` of a row in `units`. A `null` statement
means that this order had ended. `swapped` gives two statements that change
places although one writes what the other uses. -/
def ScheduleFailure.toJson (failure : ScheduleFailure) : Lean.Json :=
  let { why, left, right, onlyLeft, onlyRight, name, swapped } := failure.refusal
  let stop (stop : Option Relational.Stop) := (stop.map (·.toJson)).getD .null
  let missing := failure.missing.toList.map fun lines => ("missingHostLines", lines.toJson)
  Lean.Json.mkObj <|
    [("why", .str why.label)] ++
    name.toList.map (fun name => ("binding", .str name)) ++
    swapped.toList.map (fun (a, b) => ("swapped", Lean.toJson [a, b])) ++
    [("original", stop left), ("candidate", stop right),
     ("onlyOriginal", Lean.toJson onlyLeft), ("onlyCandidate", Lean.toJson onlyRight),
     ("units", .arr (failure.units.map ScheduleUnit.toJson).toArray),
     ("candidateOrder", .arr (failure.candidateOrder.map CandidateVisit.toJson).toArray)] ++ missing

end Debundle.Checker

end
