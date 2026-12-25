module

import Cli.Application.Profile
public import Cli.Application.PublishGraph
public import Checker.Discover
public import Request.Parse
public import EsmSplit.ESTreeUnits
public import EsmSplit.ModuleFiles

public section

open Debundle.Request Debundle.Checker

open Lean (Json)
open EsmSplit.ModuleFiles

namespace Debundle.Cli

/-- The module name of a dependency-free input at path `name`: its first operation's module.
An input that uses `import()` or `import.meta` resolves against its path, so it keeps it. -/
private def logicalEntry (name : String) (nodes : Array ESTree.TopLevel) (requests : List Operation) :
    Except String String := do
  let some module := requests.head?.bind (·.modules.head?) | throw "expected at least one operation"
  if module != name && (← LocationUses.scan none [(name, nodes)]).dependent then
    throw s!"the operation module `{module}` must name the input `{name}`, which uses import() or import.meta"
  return module

/-- Keep the original coordinates and the strict replay of exactly the
accepted operations. A refused rename must never affect the site scan. -/
structure CheckedLog (context : CheckContext) (ps : List CoreJS.HostPromise) (entry : String)
    (input : GraphInput) (requests : List Operation) (existing : List String)
    (keepGoing : Bool) where
  initial : GraphState
  graph : ReportedGraph context
  refused : List LogRefusal
  initialized : GraphState.init ps entry input = .ok initial
  applied : applyAll (·.apply · existing) initial
    (if keepGoing then acceptedOperations requests refused else requests) = .ok graph.val

def checkedGraphLog (promises : List CoreJS.HostPromise) (entry : String) (input : GraphInput)
    (requests : List Operation) (existing : List String) (keepGoing : Bool) (refusal : IO.Ref (Option LogRefusal))
    (guarantees : ReportSink) (record : List LogRefusal → IO Unit := fun _ => pure ()) :
    IO (CheckedLog guarantees.toCheckContext promises entry input requests existing keepGoing) := do
  IO.ofExcept (Operation.checkEntry entry requests)
  let start ← timedStage "link" fun _ => IO.ofExcept (show Except String { s // GraphState.init promises entry input = .ok s } from
    match GraphState.init promises entry input with
    | .error why => .error why
    | .ok init => .ok ⟨init, rfl⟩)
  guarantees.warnLapse start.val
  let accepted (refused : List LogRefusal) := (requests.zipIdx 1).filterMap fun (request, n) =>
    if refused.any (·.operation == n) then none else some (n, request)
  if partialLog : keepGoing then
    match run : applyKeepGoing (·.apply · existing) start.val requests with
    | (state, refused) =>
      -- Preserve the decisions even if startup subsequently fails.
      record refused
      let (⟨report⟩, source) ← timedStage "startup" fun _ => state.report guarantees (accepted refused)
      if !refused.isEmpty && refused.length == requests.length then
        throw (IO.userError "every operation was refused")
      return ⟨start.val, ⟨state, report, source⟩, refused, start.property, by
        rw [ite_eq_left partialLog]; exact applyKeepGoing_replay run⟩
  else
    match run : applyAll (·.apply · existing) start.val requests with
    | .error why => ofLog refusal guarantees.finding (.error why)
    | .ok state =>
      record []
      let (⟨report⟩, source) ← timedStage "startup" fun _ => state.report guarantees (accepted [])
      return ⟨start.val, ⟨state, report, source⟩, [], start.property, by rw [ite_eq_right partialLog]; exact run⟩

/-- `record` receives the refused operations once all are checked, before
anything is published. Without `keepGoing`, `refusal` receives the refusal. -/
def runSource (promises : List CoreJS.HostPromise) (hostModules : List String) (baseUrl : Option String)
    (emptyMap staticResolve : Bool) (path out work : System.FilePath)
    (requests : List Operation) (standIns keepGoing : Bool) (maxImportDepth : Option Nat)
    (refusal : IO.Ref (Option LogRefusal)) (guarantees : ReportSink)
    (record : List LogRefusal → IO Unit) : IO (Completion guarantees.toCheckContext true) := do
  let parsed ← timedStage "parse" fun _ => loadModule path (baseUrl := baseUrl)
    (collectConstructorOffsets := guarantees.frameMap.isSome) (identifierSpans := staticResolve)
    (staticResolve := staticResolve)
  let some name := path.fileName | throw (IO.userError "expected an input filename")
  let entry ← IO.ofExcept
    (GraphModule.fromAST name parsed.program parsed.writtenImports parsed.constructorOffsets)
  let deps ← IO.ofExcept (entry.dependencies.mapError fun why => s!"{name}: {why}")
  let root := path.parent.getD "."
  let existing ← (requests.flatMap (·.targets)).filterM fun (target : String) => (root / target).pathExists
  let absentKeys := CoreJS.HostPromise.importMetaAbsentKeys promises
  let profile := guarantees.deployment.profile
  -- Without dependencies, the first operation's module names the input, as in annotated AST mode.
  let name ← if deps.isEmpty then IO.ofExcept (logicalEntry name entry.nodes requests) else pure name
  let entry := { entry with name }
  IO.ofExcept (EsmSplit.validateModulePaths [name])
  let files ← timedStage "discover" fun _ => discover entry deps root standIns (requests.flatMap (·.modules))
    absentKeys hostModules baseUrl emptyMap staticResolve guarantees.frameMap.isSome profile
  let ⟨initial, graph, refused, initialized, applied⟩ ←
    timedStage "log" fun _ => checkedGraphLog promises name files requests existing keepGoing refusal guarantees record
  let accepted := if keepGoing then acceptedOperations requests refused else requests
  let verify (tree : Readback) (actual : Except String CoreJS.Program)
      (read : actual = .ok graph.val.checked.program)
      (decode : files.standIns = [] → GraphRealization.FullDecode files graph.val tree actual)
      (report : GraphReport guarantees.toCheckContext graph.val) :
      Except String (PLift ((files.standIns = [] → GraphRealization.Realized files initial graph.val accepted tree) ∧
        graph.val.Readback guarantees.goal.skipStartup actual)) := do
    let ⟨sites⟩ ← show Except String (PLift (files.standIns = [] →
        GraphRealization.Realized files initial graph.val accepted tree)) from do
      if full : files.standIns = [] then
        let ⟨physical⟩ ← GraphRealization.checkSites files initial graph.val tree full (decode full)
        return ⟨fun _ => physical.strict initialized applied⟩
      else return ⟨fun h => False.elim (full h)⟩
    let ⟨verified⟩ ← graph.val.checkReadback read report
    pure (PLift.up (And.intro sites verified))
  publishGraph guarantees graph files out work maxImportDepth none initial accepted
    (fun tree _ => files.standIns = [] → GraphRealization.Realized files initial graph.val accepted tree)
    verify (fun _ _ sites full => ⟨sites full, GraphState.applyAll_preservesPublicExports applied⟩)

end Debundle.Cli

end
