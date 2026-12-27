module

public import Cli.Application.RunAuthored

public section

open Debundle.Request Debundle.Checker

open Lean (Json)

namespace Debundle.Cli

/-- Diagnostics and progress retained even when publication fails. -/
structure RunReport where
  flags : Flags
  host : AuthoredSpec.HostSpec
  deployment : Deployment
  authored : Bool
  progress : RunProgress
  warnings : List Json
  startup : Option Report

structure PublicationReceipt where
  context : CheckContext
  physical : Bool
  done : Completion context physical
  frameMap : Option Json
  report : RunReport

/-- Success is indexed by whether the caller requested a trial. In particular,
a trial caller never has to handle a published tree. -/
inductive RunResult : Bool → Type where
  | selected (rows : List SelectionRow) (report : RunReport) : RunResult true
  | provisional (report : RunReport) : RunResult true
  | published (receipt : PublicationReceipt) : RunResult false
  | partiallyPublished (receipt : PublicationReceipt) : RunResult false
  | rejected (reason : String) (report : Option RunReport) : RunResult trial

abbrev TrialResult := RunResult true

def RunResult.reject (reason : String) : RunResult trial := .rejected reason none

private def selectionJson (row : SelectionRow) : Json :=
  Json.mkObj [
    ("chunk", .str row.chunk), ("file", .str row.file), ("owner", .str row.owner),
    ("kind", .str (match row.kind with | .member => "member" | .sourceMatch => "source_match")),
    ("selectorIndex", Lean.toJson row.selectorIndex), ("unit", Lean.toJson row.unit),
    ("binding", Lean.toJson row.binding), ("name", Lean.toJson row.name)]

private def RunReport.fields (result : RunReport) (fields : List (String × Json)) : List (String × Json) :=
  let flagged := result.flags
  let deployment := result.deployment
  let host := result.host
  let promises := host.promises.given
  let fields := fields ++ [("mode", .str flagged.goal.label)]
  let fields := if flagged.absentGlobals.isEmpty then fields else
      fields ++ [("referenceAbsentGlobals", Lean.toJson flagged.absentGlobals)]
  let fields := if flagged.freshGlobals.isEmpty then fields else
      fields ++ [("referenceFreshGlobals", Lean.toJson flagged.freshGlobals)]
  let fields := if promises.isEmpty then fields else fields ++ [("hostPromises", hostPromisesJson host.promises)]
  let warned := result.warnings
  let fields := if warned.isEmpty then fields else fields ++ [("warnings", .arr warned.toArray)]
  let fields := if flagged.allowCompilation then
      fields ++ [("referenceStringCompilation", .bool true)] else fields
  let fields := fields ++ flagged.errorRealm.toList.map fun snapshot =>
    ("referenceErrorRealm", Json.str (match snapshot with
      | .node => "node" | .standard => "standard" | .chromium => "chromium"))
  let fields := fields ++ deployment.json?.toList.map fun json => ("deployment", json)
  let fields := if host.resolveByPath then fields ++ [("importMetaResolve", .str "by_path")] else fields
  let fields := if host.modules.isEmpty then fields else fields ++ [("hostModules", Lean.toJson host.modules)]
  let fields := fields ++ host.rootUrl.toList.map fun url => ("rootUrl", .str url)
  let checked := result.progress.history
  let refusalField (name : String) (refused : Option LogRefusal) : List (String × Json) :=
    (refused.map fun r => [(name, Json.mkObj (("operation", Lean.toJson r.operation) :: r.refusal.fields))]).getD []
  let fields := fields ++ refusalField "refusal" result.progress.refusal
  let selectorFailureFields := match result.progress.selectorFailure.bind (·.selectorFailure) with
    | none => []
    | some diagnostics => [("selectorFailure", diagnostics)]
  let fields := fields ++ selectorFailureFields
  let fields := fields ++ checked.fields flagged.keepGoing
  let fields := if result.authored then
      fields ++ [("renameMembers", .bool (flagged.renames.getD false))] else fields
  let fields := match result.startup with
    | none => fields
    | some { proved, reference, entry, promised, hostEntries, startupBlocker } =>
      fields ++ startupBlocker.toList.map (fun b => ("startupBlocker", Json.str b)) ++
        [("entry", .str entry), ("guarantee", .str "all_outcomes"), ("hostPromisesUsed", .bool promised),
          ("guarantees", .arr (proved.map Proved.toJson).toArray)] ++
        (if hostEntries.isEmpty then [] else [("hostEntries", .arr (hostEntries.map (·.toJson)).toArray)]) ++ reference.toList.map (("reference", ·))
  fields

private def PublicationReceipt.fields (receipt : PublicationReceipt) : List (String × Json) :=
  let done := receipt.done
  let physical := receipt.physical
  let scope := if physical then "files" else "ast"
  let fields := [("modules", Lean.toJson ((done.program.modules.map (·.name)).filter fun name =>
      !SplitPlan.hostModuleName name)),
    ("scope", .str scope), ("presentation", .str "common_display")]
  let fields := if receipt.context.goal == .equivalence then fields else
    fields ++ [("referenceFuel", Lean.toJson referenceFuel)]
  let evidence := if strict : receipt.context.goal.skipStartup = false then
      [("certificateStartup", (done.startup strict).val)]
    else []
  let evidence := evidence ++ receipt.frameMap.toList.map fun result => ("frameMap", result)
  receipt.report.fields (fields ++ evidence)

def RunResult.status : RunResult trial → String
  | .provisional _ | .selected .. => "provisional"
  | .rejected .. => "rejected"
  | .published _ => "accepted"
  | .partiallyPublished _ => "partial"

def RunResult.toJson (result : RunResult trial) : Json :=
  verdict result.status (match result with
    | .provisional report => report.fields [("scope", .str "layout")]
    | .selected rows report =>
      report.fields [("scope", .str "selectors"), ("selection", .arr (rows.map selectionJson).toArray)]
    | .rejected reason report =>
      let fields := [("reason", .str reason)]
      match report with
      | some details => details.fields fields
      | none => fields
    | .published receipt | .partiallyPublished receipt => receipt.fields)

def RunResult.write (result : RunResult trial) : IO UInt32 := do
  IO.println result.toJson.compress
  return match result with
    | .rejected .. => 1
    | .partiallyPublished _ => 2
    | .published _ | .provisional _ | .selected .. => 0

end Debundle.Cli

end
