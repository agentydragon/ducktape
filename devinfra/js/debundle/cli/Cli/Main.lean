module

import Cli.Application.RunAuthored
import Cli.Application.RunLog
import Cli.Args
import Cli.Reporting.Refusal
import Cli.Reporting.Guarantee
import Checker.Schedule.Report
import Checker.Deployment.Request
import Checker.FreshGlobal
import Checker.Receipt
import Request.Parse
import EsmSplit.ModuleFiles

public section

open Debundle.Request Debundle.Checker

open Lean (Json)
open EsmSplit.ModuleFiles
open CoreJS.LinkedBehavior (Strength)

namespace Debundle.Cli

def main (args : List String) : IO UInt32 := do
  let kept ← IO.mkRef ({} : Receipt.History)
  let refusal ← IO.mkRef (none : Option LogRefusal)
  let selectorFailure ← IO.mkRef (none : Option Json)
  let reported ← IO.mkRef (none : Option Report)
  let (flagged, args) ← match flags {} args with
    | .ok parsed => pure parsed
    | .error why =>
      IO.println (verdict "rejected" [("reason", .str why)]).compress
      return 1
  let keepGoing := false
  let emptyMap := flagged.emptyMap
  let standIns := false
  let frameMap ← IO.mkRef (none : Option Json)
  let guarantees : ReportSink :=
    { report := reported, frameMap := if flagged.frameMap then some frameMap else none }
  let promises : List CoreJS.HostPromise := []
  let report (fields : List (String × Json)) : IO (List (String × Json)) := do
    let fields := fields ++ [("mode", .str "equivalence-only")]
    let fields := if emptyMap then fields ++ [("browserEmptyImportMap", .bool true)] else fields
    let checked ← kept.get
    let refusalField (name : String) (refused : Option LogRefusal) : List (String × Json) :=
      (refused.map fun r => [(name, Json.mkObj (("operation", Lean.toJson r.operation) :: r.refusal.fields))]).getD []
    let fields := fields ++ refusalField "refusal" (← refusal.get)
    let selectorFailureFields := match ← selectorFailure.get with
      | none => []
      | some diagnostics => [("selectorFailure", diagnostics)]
    let fields := fields ++ selectorFailureFields
    let fields := fields ++ checked.fields keepGoing
    let fields := if args.head? == some "--spec-config" then
        fields ++ [("renameMembers", .bool (flagged.renames.getD false))] else fields
    -- Each check relates its layout to the original, so the published output has the last one's strength.
    let fields := match ← reported.get with
      | none => fields
      | some r =>
        fields ++ [("entry", .str r.entry), ("proofRoute", .str r.route), ("proofEvidence", .str r.evidence),
          ("guarantee", .str r.strength.label)] ++ r.allOutcomesFailure.toList.map fun failure =>
          ("allOutcomesFailure", failure.toJson flagged.reportExchanges)
    return fields
  let finish (done : Completion) (extra : List (String × Json)) : IO UInt32 := do
    let fields := extra ++ [("modules", Lean.toJson (done.program.modules.map (·.name))),
      ("scope", .str "files"), ("agreement", .str "all-budget-runs"), ("presentation", .str "common-display")]
    let evidence := (← frameMap.get).toList.map fun result => ("frameMap", result)
    IO.println (verdict "accepted" (← report (fields ++ evidence))).compress
    return 0
  try
    if args.head? == some "--spec-config" then
      let (rawOptions, rest) ← IO.ofExcept (resolvedArgs {} args)
      let [entry, out] := rest | throw (IO.userError usage)
      let options ← IO.ofExcept (ResolvedArgs.validate rawOptions)
      let mut bound : Std.HashMap String String := {}
      for pair in options.chunks do
        let [id, file] := pair.splitOn "=" | throw (IO.userError s!"expected --chunk ID=MODULE, got {pair}")
        if bound.contains id then throw (IO.userError s!"chunk {id} is bound twice")
        bound := bound.insert id file
      let chunkModules : List Resolved.ChunkModule := bound.toList.map fun (chunk, module) => { chunk, module }
      -- A chunk binding names its module for authored `chunk:` import entries.
      let outDir ← IO.ofExcept (outputDirectory out)
      let renameMembers := flagged.renames.getD false
      let done ← IO.FS.withTempDir fun work => do
        let tree ← AuthoredSpec.loadTree options.config options.modulesRoot options.modulesManifest
        runAuthored promises emptyMap entry outDir work tree chunkModules standIns
          flagged.maxImportDepth renameMembers kept refusal selectorFailure guarantees
      return ← finish done []
    if flagged.renames.isSome then throw (IO.userError "--renames requires --spec-config")
    let [sourcePath, operationPath, output] := args | throw (IO.userError usage)
    let log ← readJson operationPath
    let requests ← IO.ofExcept (Operation.parseLog log)
    let rows := match log with
      | .arr rows => rows
      | _ => #[]
    let record (refused : List LogRefusal) : IO Unit := do
      kept.set {
        checks := (requests.zipIdx 1).filterMap fun (request, n) =>
          if refused.any (·.operation == n) then none else some ⟨[n], request⟩
        refused := refused.map fun r => refusalJson r rows[r.operation - 1]! }
    let out ← IO.ofExcept (outputDirectory output)
    let done ← IO.FS.withTempDir fun work =>
      runSource promises emptyMap sourcePath out work requests standIns flagged.maxImportDepth refusal guarantees record
    let single := match requests with
      | [.move request] => [("source", Json.str request.source), ("target", Json.str request.target)]
      | _ => []
    finish done single
  catch e =>
    IO.println (verdict "rejected" (← report [("reason", .str e.toString)])).compress
    pure 1

end Debundle.Cli

def main (args : List String) : IO UInt32 := Debundle.Cli.main args

end
