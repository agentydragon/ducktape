module

import Cli.Application.Run
public import Cli.Args
import OperationLog.Fields

public section

open Debundle.Request Debundle.Checker

open Lean (Json)
open SplitPlan.ModuleFiles

namespace Debundle.Cli

private structure ReplTry where
  id : Json
  options : ResolvedArgs

private def replResult (id : Json) (snapshot status : String)
    (fields : List (String × Json) := []) : Json :=
  Json.mkObj ([ ("event", .str "result"), ("id", id), ("snapshot", .str snapshot),
    ("status", .str status) ] ++ fields)

private def decodeReplTry (json : Json) (snapshot : String) : Except String ReplTry := do
  RequestFields.checkFields "REPL request" "try"
    ["id", "op", "snapshot", "spec", "modules", "manifest", "chunks"] json
  let id ← json.getObjValAs? String "id"
  let op ← json.getObjValAs? String "op"
  unless op == "try" do throw s!"unknown operation {repr op}"
  let suppliedSnapshot ← json.getObjValAs? String "snapshot"
  unless suppliedSnapshot == snapshot do throw "stale snapshot"
  let spec ← json.getObjValAs? String "spec"
  let modules ← json.getObjValAs? String "modules"
  let chunks ← json.getObjValAs? (Array String) "chunks"
  let manifest ← RequestFields.optionalField "try" json "manifest" (Lean.fromJson? (α := String))
  return { id := .str id, options := {
    config := spec, modulesRoot := modules, modulesManifest := manifest.map System.FilePath.mk, chunks } }

private def replSettingsAllowed (flagged : Flags) : Bool :=
  flagged.goal != .preview && !flagged.frameMap && !flagged.keepGoing &&
    flagged.deployment.isNone &&
    flagged.freshGlobals.isEmpty && flagged.absentGlobals.isEmpty && flagged.errorRealm.isNone &&
    !flagged.allowCompilation && flagged.maxImportDepth.isNone

private def executeReplTry (flagged : Flags) (entry snapshot : String)
    (cache : IO.Ref (Option TrialInput)) (request : ReplTry) : IO Json := do
  let result ← runTrial flagged ⟨request.options, entry⟩ cache .session
  return replResult request.id snapshot result.status [("verdict", result.toJson)]

/-- Keep the loaded graph alive for one JSONL session. The ready event commits
to the entry and all of its transitive dependencies. -/
def runRepl (flagged : Flags) (entry : String) : IO UInt32 := do
  if flagged.host.resolveByPath then
    throw (IO.userError "`import_meta.resolve: by_path` is unavailable with --repl")
  unless replSettingsAllowed flagged do
    throw (IO.userError "--repl requires equivalence trials without deployment, reference or publication flags")
  let load ← prepareAuthoredInput (← EntryFile.locate entry flagged.graphRoot) flagged.host .openWorldReferences
    (renameMembers := flagged.renames.getD false)
  let cache ← IO.mkRef (some (← (← load []).startLink))
  let nonce ← IO.monoNanosNow
  let snapshot := s!"snapshot-{nonce}"
  IO.println (Json.mkObj [
    ("event", .str "ready"), ("version", Lean.toJson (1 : Nat)), ("snapshot", .str snapshot)
  ]).compress
  (← IO.getStdout).flush
  let stdin ← IO.getStdin
  let replFlags := { flagged with goal := .equivalence }
  repeat
    let line ← stdin.getLine
    if line.isEmpty then break
    let response ← match Json.parse line with
      | .error why => pure <| replResult Json.null snapshot "error" [("reason", .str why)]
      | .ok value => do
        match decodeReplTry value snapshot with
        | .error why =>
          let id := (value.getObjValAs? String "id").toOption.map Json.str |>.getD Json.null
          pure <| replResult id snapshot "error" [("reason", .str why)]
        | .ok request => executeReplTry replFlags entry snapshot cache request
    IO.println response.compress
    (← IO.getStdout).flush
  return 0

end Debundle.Cli

end
