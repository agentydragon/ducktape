module

import Cli.Application.Publish
public import Cli.Application.RunAuthored
import Cli.Application.RunLog
public import Cli.Args
import Cli.Reporting.Refusal
import Cli.Reporting.Guarantee
import Checker.Startup.DeploymentRequest
import Checker.Statement.FreshGlobal
import Checker.Ownership.Receipt
import OperationLog.Fields
import OperationLog.Parse
import SplitPlan.ModuleFiles

public section

open Debundle.Request Debundle.Checker

open Lean (Json)
open SplitPlan.ModuleFiles

namespace Debundle.Cli

/-- Both a command-line trial and a REPL proposal name one spec and entry. -/
structure TrialRequest where
  options : ResolvedArgs
  entry : String

inductive TrialOrigin where
  | commandLine
  | session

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

private def RunResult.reject (reason : String) : RunResult trial := .rejected reason none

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

private def RunResult.status : RunResult trial → String
  | .provisional _ | .selected .. => "provisional"
  | .rejected .. => "rejected"
  | .published _ => "accepted"
  | .partiallyPublished _ => "partial"

private def RunResult.toJson (result : RunResult trial) : Json :=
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

private def RunResult.write (result : RunResult trial) : IO UInt32 := do
  IO.println result.toJson.compress
  return match result with
    | .rejected .. => 1
    | .partiallyPublished _ => 2
    | .published _ | .provisional _ | .selected .. => 0

private structure AuthoredInput where
  options : ResolvedArgs
  entry : String
  out : Option String
  tree : AuthoredSpec.Tree

private def parseAuthored (args : List String) (trial : Bool) : Except String (TrialRequest × Option String) := do
  let (rawOptions, rest) ← resolvedArgs {} args
  let (entry, out) ← match rest, trial with
    | [entry, out], false => pure (entry, some out)
    | [entry], true => pure (entry, none)
    | _, _ => throw usage
  return (⟨← ResolvedArgs.validate rawOptions, entry⟩, out)

private inductive RunInput where
  | authored (request : Except String (TrialRequest × Option String))
  | operations (args : List String)

private def readAuthored (request : Except String (TrialRequest × Option String)) : IO AuthoredInput := do
  let (⟨options, entry⟩, out) ← IO.ofExcept request
  return { options, entry, out, tree := ← AuthoredSpec.loadTree options.config options.modulesRoot options.modulesManifest }

/-- The host that a run assumes. A REPL session loads its graph under the host on the command line, so there
`runAuthored` compares a spec's section with that one. -/
private def AuthoredInput.host (input : AuthoredInput) (flagged : Flags) (session : Bool) :
    Except String AuthoredSpec.HostSpec := do
  unless session || flagged.hostFile.isNone do throw "--host is for an input without a spec; use the spec's `host` section"
  unless session || flagged.graphRoot.isNone do
    throw "--graph-root is for an input without a spec; the main chunk's `file` or --chunk fixes the root of a spec's graph"
  match input.tree.config.host with
  | none => return flagged.host
  | some host => return host

private def AuthoredInput.locate (input : AuthoredInput) (chunkModules : List Resolved.ChunkModule) : IO EntryFile :=
  match chunkModules.find? (·.chunk == input.tree.config.mainChunkId) with
  | some main => EntryFile.named input.entry main.module
  | none => EntryFile.locate input.entry none

/-- Certified mode requires exact equivalence and normal entry execution.
Exit codes: 0 when every operation is accepted, 2 when `--keep-going`
published the accepted operations and refused others, 1 when nothing was
published (a refused input, operation log or output, or every operation refused).

An authored placement with a `startup` deployment section also requires
normal startup and matching observations in that deployment before publication.
Its evidence is reported only after the output passes readback. -/
private def runOne (flagged : Flags) (request : RunInput) (mode : AuthoredMode trial)
    (proposalIndex : Option Nat := none) (origin : TrialOrigin := .commandLine) : IO (RunResult trial) := do
  let session := origin matches .session
  let progress ← IO.mkRef ({} : RunProgress)
  let reported ← IO.mkRef (none : Option Report)
  let authored := request matches .authored _
  let args := match request with | .operations args => args | .authored _ => []
  let emitFinding (kind : String) (claims : Json) : IO Unit := do
    let event := Json.mkObj <| [("event", .str "finding"), ("kind", .str kind), ("claims", claims)] ++
      proposalIndex.toList.map fun index => ("index", Lean.toJson index)
    IO.eprintln event.compress
    (← IO.getStderr).flush
  if trial && (!authored || flagged.goal != .equivalence || flagged.frameMap ||
      flagged.maxImportDepth.isSome) then
    emitFinding "refusal" (Json.mkObj [("reason", .str
      "trials require --equivalence-only and an authored spec without publication or report flags")])
    return .reject "trials require --equivalence-only and an authored spec without publication or report flags"
  -- Use the non-startup checker, but require full physical readback and
  -- exact machine evidence before the staging directory can be promoted.
  if (flagged.goal == .equivalence) && (flagged.keepGoing ||
      flagged.deployment.isSome ||
      flagged.errorRealm.isSome || flagged.allowCompilation || !flagged.freshGlobals.isEmpty ||
      !flagged.absentGlobals.isEmpty || (!authored && args.length != 3)) then
    emitFinding "refusal" (Json.mkObj [("reason", .str
      "--equivalence-only requires atomic file output without --placement-only or host configuration")])
    return .reject "--equivalence-only requires atomic file output without --placement-only, a deployment or reference settings"
  if flagged.errorRealm.isSome && flagged.deployment.isSome then
    return .reject "--reference-error-realm conflicts with --deployment"
  let input ← match request with
    | .authored spec => some <$> (readAuthored spec).toBaseIO
    | .operations _ => pure none
  -- An error in the spec is reported below, after the errors in the flags.
  let selected : Except String AuthoredSpec.HostSpec := match input with
    | some (.ok input) => input.host flagged session
    | _ => pure flagged.host
  let host := selected.toOption.getD flagged.host
  let promises := host.promises.given
  let deployment ← try
    match flagged.deployment with
    | none => pure (Deployment.reference flagged.errorRealm flagged.allowCompilation flagged.freshGlobals flagged.absentGlobals)
    | some file =>
      let json ← readJson file
      let deployment ← IO.ofExcept ((Deployment.parse json).mapError fun error => s!"{file}: {error}")
      if let .window window := deployment then
        if promises.contains CoreJS.HostPromise.ecmascriptGlobal then
          throw (IO.userError "a Window deployment needs `window` in the `host` section's `builtins`")
        let facts := CoreJS.HostPromise.premisesFor (host.promises.entries.map Prod.fst)
        IO.ofExcept (window.checkPromises facts)
      pure deployment
    catch e =>
      return .reject e.toString
  unless flagged.freshGlobals.isEmpty && flagged.absentGlobals.isEmpty do
    if flagged.deployment.isSome || !FreshGlobal.compatible
        promises (flagged.freshGlobals ++ flagged.absentGlobals) flagged.allowCompilation then
      return .reject "global observations require an isolated reference world"
  let { keepGoing, .. } := flagged
  let standIns := flagged.goal == .preview && flagged.standIns
  let frameMap ← IO.mkRef (none : Option Json)
  let warnings ← IO.mkRef ([] : List Json)
  let guarantees : ReportSink :=
    { budgetMs := flagged.referenceBudgetMs, report := reported, warnings
      frameMap := if flagged.frameMap then some frameMap else none
      goal := flagged.goal, host,
      deployment,
      finding := emitFinding }
  let report : IO RunReport := do
    return ⟨flagged, host, deployment, authored, ← progress.get, ← warnings.get, ← reported.get⟩
  let finish {physical} (done : Completion guarantees.toCheckContext physical) : IO (RunResult false) := do
    let receipt : PublicationReceipt := ⟨guarantees.toCheckContext, physical, done, ← frameMap.get, ← report⟩
    return if receipt.report.progress.history.refused.isEmpty then .published receipt else .partiallyPublished receipt
  let completed {b : Bool} (result : AuthoredResult guarantees.toCheckContext b) : IO (RunResult b) :=
    match result with
    | .published done => do
      Runtime.forget done
      finish done
    | .selected rows => do return .selected rows (← report)
    | .provisional => do return .provisional (← report)
  try
    discard <| IO.ofExcept selected
    if host.resolveByPath && flagged.goal != .equivalence then
      throw (IO.userError "`import_meta.resolve: by_path` in the `host` section requires --equivalence-only")
    if let .nodeVm _ := deployment then
      unless promises.contains .ecmascriptGlobal do
        throw (IO.userError "node_isolated_vm requires `builtins: [ecmascript]` in the `host` section")
      if flagged.allowCompilation then
        throw (IO.userError "node_isolated_vm conflicts with --reference-string-compilation")
    if let .nodeNativeSource _ := deployment then
      if promises.contains .windowStartup then
        throw (IO.userError "node_native_source conflicts with `window` in the `host` section's `builtins`")
      if flagged.allowCompilation then
        throw (IO.userError "node_native_source conflicts with --reference-string-compilation")
    if let .standalone := deployment then
      unless promises.isEmpty do
        throw (IO.userError "standalone_ecmascript has writable globals and does not accept host promises")
      if flagged.goal.skipStartup then throw (IO.userError "standalone_ecmascript requires certified startup")
    if flagged.allowCompilation && !promises.contains .ecmascriptGlobal then
      throw (IO.userError "--reference-string-compilation requires `builtins: [ecmascript]` in the `host` section")
    if let some authoredInput := input then
      if keepGoing then throw (IO.userError "--keep-going is only available for raw operation logs")
      let authoredInput ← IO.ofExcept authoredInput
      let { options, entry, out, tree } := authoredInput
      if deployment.startup?.isSome && standIns then
        throw (IO.userError "deployment startup requires --lower-all and an atomic authored placement")
      let mut bound : Std.HashMap String String := .ofList
        (tree.config.chunks.toList.filterMap fun chunk => chunk.file.map (chunk.id, ·))
      for pair in options.chunks do
        let [id, file] := pair.splitOn "=" | throw (IO.userError s!"expected --chunk ID=MODULE, got {pair}")
        if bound.contains id then throw (IO.userError s!"chunk {id} is bound twice")
        bound := bound.insert id file
      let chunkModules : List Resolved.ChunkModule := bound.toList.map fun (chunk, module) => { chunk, module }
      -- A chunk binding names its module for authored `chunk:` import entries.
      let outDir ← out.mapM fun dir => IO.ofExcept (outputDirectory dir)
      let renameMembers := flagged.renames.getD false
      let done ← IO.FS.withTempDir fun work => do
        let source ← if session then EntryFile.locate entry flagged.graphRoot else authoredInput.locate chunkModules
        runAuthored host source (outDir.getD work) work tree chunkModules standIns
          flagged.maxImportDepth renameMembers progress guarantees mode
      return ← completed done
    let raw : IO (RunResult false) := do
      if deployment.startup?.isSome then
        throw (IO.userError "deployment startup replay requires an authored selector spec")
      if flagged.renames.isSome then throw (IO.userError "--renames requires --spec-config")
      let (sourcePath, operationPath, output) ←
        match args with
        | [ast, op] => pure (ast, op, none)
        | [js, op, out] => pure (js, op, some out)
        | _ => throw (IO.userError usage)
      let log ← readJson operationPath
      let requests ← IO.ofExcept (Operation.parseLog log)
      let rows := match log with
        | .arr rows => rows
        | _ => #[]
      let record (refused : List LogRefusal) : IO Unit := do
        progress.modify fun p => { p with history := {
          checks := (requests.zipIdx 1).filterMap fun (request, n) =>
            if refused.any (·.operation == n) then none else some ⟨[n], request⟩
          refused := refused.map fun r => refusalJson r rows[r.operation - 1]! } }
      let done ← IO.FS.withTempDir fun work =>
        match (motive := (path : Option String) → IO (Completion guarantees.toCheckContext path.isSome)) output with
        | none => do
          if flagged.frameMap then throw (IO.userError "--frame-map needs an output directory")
          if keepGoing then throw (IO.userError "--keep-going needs an output directory")
          if flagged.graphRoot.isSome then throw (IO.userError "--graph-root needs a JavaScript entry")
          let ast ← readProgram sourcePath
          let some module := requests.head?.bind (·.modules.head?) |
            throw (IO.userError "expected at least one operation")
          -- The AST has no file path. The first operation's module names the input.
          let file ← IO.ofExcept (GraphModule.fromAST module ast)
          let graph : GraphInput := {
            sharedMeta := CoreJS.HostPromise.sharedMeta promises ++ host.modules.map .hostImport
            profile := deployment.profile }
          let input ← IO.ofExcept (graph.push file)
          let ⟨_, graph, _, _, _⟩ ← checkedGraphLog promises module input requests [] false (RunProgress.refuse progress) guarantees record
          IO.ofExcept (checkImportDepth graph.val.checked.program flagged.maxImportDepth)
          return ⟨graph.val.checked.program, nofun, fun strict =>
            ⟨guarantees.toCheckContext.normalStartup, .ast graph (graph.property strict)⟩⟩
        | some path => do
          let out ← IO.ofExcept (outputDirectory path)
          runSource host (← EntryFile.locate sourcePath flagged.graphRoot) out work requests standIns keepGoing
            flagged.maxImportDepth (RunProgress.refuse progress) guarantees record
      finish done
    let operations {b : Bool} (action : AuthoredMode b) : IO (RunResult b) :=
      match action with
      | .publish => raw
      | .trial _ | .selectors _ => pure (.reject "trials require an authored spec")
    operations mode
  catch e =>
    if (← progress.get).refusal.isNone then
      guarantees.finding "refusal" (Json.mkObj [("reason", .str e.toString)])
    return .rejected e.toString (some (← report))

/-- Check one proposal against a shared graph. A session fixes the entry and
host at startup; a command-line trial derives them from the authored spec. -/
def runTrial (flagged : Flags) (request : TrialRequest) (cache : IO.Ref (Option TrialInput))
    (origin : TrialOrigin := .commandLine) (proposalIndex : Option Nat := none) : IO TrialResult := do
  runOne flagged (.authored (.ok (request, none))) (.trial cache) proposalIndex origin

private def runCli (flagged : Flags) (args : List String) (mode : AuthoredMode trial)
    (index : Option Nat := none) : IO (RunResult trial) := do
  unless args.head? == some "--spec-config" do
    return ← runOne flagged (.operations args) mode index
  let parsed := parseAuthored args trial
  runOne flagged (.authored parsed) mode index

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
private def runRepl (flagged : Flags) (entry : String) : IO UInt32 := do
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

/-- Every proposal starts from the original linked graph for this invocation
and gets its own receipt, candidate link and proof. -/
def main (args : List String) : IO UInt32 := do
  try
    let (parsed, rest) ← IO.ofExcept (flags {} args)
    let options ← match parsed.hostFile with
      | none => pure parsed
      | some file => pure { parsed with host := ← AuthoredSpec.HostSpec.read file }
    match rest with
    | "--repl" :: tail =>
      try
        let [entry] := tail | throw (IO.userError "expected --repl ENTRY")
        runRepl options entry
      catch e =>
        IO.eprintln e.toString
        return 1
    | "--trial-only" :: spec => (← runCli options spec (.trial (← IO.mkRef none))).write
    | "--trial-batch" :: tail | "--selector-batch" :: tail =>
      let mode := rest.headD ""
      let [file, entry] := tail | throw (IO.userError s!"expected {mode} FILE ENTRY")
      let rows ← IO.ofExcept (← readJson file).getArr?
      if rows.isEmpty then throw (IO.userError "expected a nonempty array of trial arguments")
      let batch : AuthoredMode true ← if mode == "--selector-batch" then
        pure (.selectors (← IO.mkRef none))
      else pure (.trial (← IO.mkRef none))
      let mut refused := false
      for (row, index) in rows.zipIdx 1 do
        let started ← IO.monoNanosNow
        let result : TrialResult ← match Lean.fromJson? (α := List String) row with
        | .error why =>
          IO.eprintln (Json.mkObj [
            ("event", .str "finding"), ("kind", .str "refusal"),
            ("index", Lean.toJson index),
            ("claims", Json.mkObj [("reason", .str why)])]).compress
          (← IO.getStderr).flush
          pure (.reject why)
        | .ok spec => runCli options (spec ++ [entry]) batch (some index)
        IO.println result.toJson.compress
        if result matches .rejected .. then refused := true
        let elapsedMs := ((← IO.monoNanosNow) - started) / 1000000
        let event := Json.mkObj [
          ("event", .str "proposal"),
          ("index", Lean.toJson index),
          ("status", .str result.status),
          ("elapsedMs", Lean.toJson elapsedMs)]
        IO.eprintln event.compress
        (← IO.getStderr).flush
        (← IO.getStdout).flush
      return if refused then 1 else 0
    | _ => (← runCli options rest .publish).write
  catch e =>
    IO.println (verdict "rejected" [("reason", .str e.toString)]).compress
    return 1

end Debundle.Cli

/-- Exit explicitly: a reference run given up after its budget may still be running. -/
def main (args : List String) : IO UInt32 := do
  let code ← Debundle.Cli.main args
  (← IO.getStdout).flush
  IO.Process.exit code.toUInt8
end
