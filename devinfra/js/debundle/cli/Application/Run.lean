module

import Cli.Args
public import Cli.Reporting.Verdict

public section

open Debundle.Request Debundle.Checker

open Lean (Json)
open SplitPlan.ModuleFiles

namespace Debundle.Cli

/-- Both a command-line trial and a REPL proposal name one spec and entry. -/
structure TrialRequest where
  options : ResolvedArgs
  entry : String

/-- Parsed command-line arguments keep publication's destination attached to
the mode that requires it. -/
private inductive ParsedRun : Bool → Type where
  | trial (request : TrialRequest) : ParsedRun true
  | publish (request : TrialRequest) (out : String) : ParsedRun false

private def ParsedRun.request {trial : Bool} : ParsedRun trial → TrialRequest
  | .trial request => request
  | .publish request _ => request

inductive TrialOrigin where
  | commandLine
  | session

private structure AuthoredInput (trial : Bool) where
  parsed : ParsedRun trial
  tree : AuthoredSpec.Tree

private inductive OutputDestination : Bool → Type where
  | publish (out : System.FilePath) : OutputDestination false
  | check : OutputDestination true

private def parseAuthored (args : List String) : (trial : Bool) → Except String (ParsedRun trial)
  | true => do
    let (rawOptions, rest) ← resolvedArgs {} args
    let [entry] := rest | throw usage
    let options ← ResolvedArgs.validate rawOptions
    return .trial ⟨options, entry⟩
  | false => do
    let (rawOptions, rest) ← resolvedArgs {} args
    let [entry, out] := rest | throw usage
    let options ← ResolvedArgs.validate rawOptions
    return .publish ⟨options, entry⟩ out

private def readAuthored {trial : Bool} (parsed : Except String (ParsedRun trial)) : IO (AuthoredInput trial) := do
  let parsed ← IO.ofExcept parsed
  let request := parsed.request
  let options := request.options
  return { parsed, tree := ← AuthoredSpec.loadTree options.config options.modulesRoot options.modulesManifest }

/-- The host that a run assumes. A REPL session loads its graph under the host on the command line, so there
`runAuthored` compares a spec's section with that one. -/
private def AuthoredInput.host (input : AuthoredInput trial) (flagged : Flags) (session : Bool) :
    Except String AuthoredSpec.HostSpec := do
  unless session || flagged.hostFile.isNone do throw "--host is only for --repl; use the spec's `host` section"
  unless session || flagged.graphRoot.isNone do
    throw "--graph-root is only for --repl; the main chunk's `file` or --chunk fixes a spec's graph root"
  match input.tree.config.host with
  | none => return flagged.host
  | some host => return host

private def AuthoredInput.locate (input : AuthoredInput trial) (chunkModules : List Resolved.ChunkModule) : IO EntryFile :=
  let entry := input.parsed.request.entry
  match chunkModules.find? (·.chunk == input.tree.config.mainChunkId) with
  | some main => EntryFile.named entry main.module
  | none => EntryFile.locate entry none

private def resolveDestination : (trial : Bool) → ParsedRun trial → IO (OutputDestination trial)
  | true, .trial _ => pure .check
  | false, .publish _ out => do
    return .publish (← IO.ofExcept (outputDirectory out))

/-- Certified mode requires exact equivalence and normal entry execution.
Exit codes: 0 when the authored spec is accepted, 1 when it is refused.

An authored placement with a `startup` deployment section also requires
normal startup and matching observations in that deployment before publication.
Its evidence is reported only after the output passes readback. -/
private def runOne (flagged : Flags) (request : Except String (ParsedRun trial))
    (mode : AuthoredMode trial)
    (proposalIndex : Option Nat := none) (origin : TrialOrigin := .commandLine) : IO (RunResult trial) := do
  let session := origin matches .session
  let progress ← IO.mkRef ({} : RunProgress)
  let reported ← IO.mkRef (none : Option Report)
  let emitFinding (kind : String) (claims : Json) : IO Unit := do
    let event := Json.mkObj <| [("event", .str "finding"), ("kind", .str kind), ("claims", claims)] ++
      proposalIndex.toList.map fun index => ("index", Lean.toJson index)
    IO.eprintln event.compress
    (← IO.getStderr).flush
  let refuse (reason : String) : IO (RunResult trial) := do
    emitFinding "refusal" (Json.mkObj [("reason", .str reason)])
    return .reject reason
  if trial && (flagged.goal != .equivalence || flagged.frameMap ||
      flagged.maxImportDepth.isSome) then
    return ← refuse "trials require --equivalence-only and an authored spec without publication or report flags"
  if flagged.goal == .equivalence then
    if let some flag := flagged.equivalenceConflict? then
      return ← refuse s!"--equivalence-only conflicts with {flag}"
  if flagged.errorRealm.isSome && flagged.deployment.isSome then
    return ← refuse "--reference-error-realm conflicts with --deployment"
  let input ← (readAuthored request).toBaseIO
  -- An error in the spec is reported below, after the errors in the flags.
  let selected : Except String AuthoredSpec.HostSpec := match input with
    | .ok input => input.host flagged session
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
    return ⟨flagged, host, deployment, ← progress.get, ← warnings.get, ← reported.get⟩
  let finish (done : Completion guarantees.toCheckContext) : IO (RunResult false) := do
    let receipt : PublicationReceipt := ⟨guarantees.toCheckContext, done, ← frameMap.get, ← report⟩
    return .published receipt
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
    let authoredInput ← IO.ofExcept input
    let request := authoredInput.parsed.request
    let options := request.options
    let entry := request.entry
    let tree := authoredInput.tree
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
    let destination ← resolveDestination trial authoredInput.parsed
    let renameMembers := flagged.renames.getD false
    let source ← if session then EntryFile.locate entry flagged.graphRoot else authoredInput.locate chunkModules
    let run {checking : Bool} (action : AuthoredMode checking) (destination : OutputDestination checking) :
        IO (AuthoredResult guarantees.toCheckContext checking) :=
      match action, destination with
      | .publish, .publish outDir => IO.FS.withTempDir fun work =>
          runAuthored host source (.publish outDir work) tree chunkModules standIns
            flagged.maxImportDepth renameMembers progress guarantees .publish
      | .trial cache, .check => runAuthored host source .check tree chunkModules standIns
        flagged.maxImportDepth renameMembers progress guarantees (.trial cache)
      | .selectors cache, .check => runAuthored host source .check tree chunkModules standIns
        flagged.maxImportDepth renameMembers progress guarantees (.selectors cache)
    let done ← run mode destination
    return ← completed done
  catch e =>
    if (← progress.get).refusal.isNone then
      guarantees.finding "refusal" (Json.mkObj [("reason", .str e.toString)])
    return .rejected e.toString (some (← report))

/-- Check one proposal against a shared graph. A session fixes the entry and
host at startup; a command-line trial derives them from the authored spec. -/
def runTrial (flagged : Flags) (request : TrialRequest) (cache : IO.Ref (Option TrialInput))
    (origin : TrialOrigin := .commandLine) (proposalIndex : Option Nat := none) : IO TrialResult := do
  runOne flagged (.ok (ParsedRun.trial request) : Except String (ParsedRun true))
    (.trial cache) proposalIndex origin

def runCli (flagged : Flags) (args : List String) (mode : AuthoredMode trial)
    (index : Option Nat := none) : IO (RunResult trial) := do
  let parsed := parseAuthored args trial
  runOne flagged parsed mode index

end Debundle.Cli

end
