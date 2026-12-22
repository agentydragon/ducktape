module

public import Checker.Diagnostics.Refusal
import Checker.Schedule.Report

public section

open Debundle.Checker

namespace Debundle.Cli

def _root_.Debundle.Checker.BackEdge.toJson (edge : BackEdge) : Lean.Json :=
  Lean.Json.mkObj [
    ("module", .str edge.module), ("publicName", .str edge.publicName), ("binding", .str edge.binding),
    ("declaringUnits", Lean.toJson (edge.declaring.map FileUnitOrdinal.toNat)),
    ("readers", .arr (edge.readers.map fun (m, units) =>
      Lean.Json.mkObj [("module", .str m), ("units", Lean.toJson (units.map FileUnitOrdinal.toNat))]).toArray)]

def _root_.Debundle.Checker.DependencyRow.toJson (row : DependencyRow) : Lean.Json :=
  Lean.Json.mkObj <|
    [("readerModule", .str row.readerModule)] ++
    (row.readerOwner.map fun owner =>
      [("readerChunk", .str owner.chunk), ("readerOwner", .str owner.owner)]).getD [] ++
    [("readerUnits", Lean.toJson (row.readerUnits.map FileUnitOrdinal.toNat)), ("binding", .str row.binding)] ++
    (row.readable.map fun readable => [("readable", .str readable)]).getD [] ++
    [("chunk", .str row.chunk), ("module", .str row.module),
     ("declaringUnit", Lean.toJson row.declaringUnit.toNat), ("status", .str row.standing.status)] ++
    (match row.standing with
      | .unclaimed => []
      | .excluded owner | .refused owner _ | .owned owner => [("owner", .str owner)]) ++
    (match row.standing with
      | .refused _ reason => [("ownerRefusal", .str reason)]
      | _ => [])

def _root_.Debundle.Checker.Refusal.fields (r : Refusal) : List (String × Lean.Json) :=
  let dependencies := r.missingDependencies.map (·.map DependencyRow.toJson) |>.getD (r.backEdges.map (·.toJson))
  let blocker := if r.kind == .publicExports then [("blocker", Lean.Json.str "export-mismatch")]
    else if r.scheduleFailure.isSome then [("blocker", Lean.Json.str "schedule-proof")]
    else []
  ("reason", .str r.reason) :: blocker ++
    (r.implicated.map fun moves => [("implicated", Lean.toJson moves)]).getD [] ++
    [("primaryCause", .str r.primaryCause.label)] ++
    (if dependencies.isEmpty then [] else [("missingDependencies", .arr dependencies.toArray)]) ++
    (r.scheduleFailure.map fun detail => [("scheduleFailure", detail.toJson)]).getD []

end Debundle.Cli

end
