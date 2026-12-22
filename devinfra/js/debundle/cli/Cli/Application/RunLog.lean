module

import Cli.Application.Profile
public import Cli.Application.PublishGraph
public import Checker.Discover
public import Checker.Ordered.Delivery
public import Request.Parse
public import EsmSplit.ESTreeUnits
public import EsmSplit.ModuleFiles

public section

open Debundle.Request Debundle.Checker

open Lean (Json)
open EsmSplit.ModuleFiles
open CoreJS.LinkedBehavior (Strength)

namespace Debundle.Cli

/-- The module name of a dependency-free input at path `name`: its first operation's module.
An input that uses `import()` or `import.meta` resolves against its path, so it keeps it. -/
private def logicalEntry (name : String) (nodes : Array ESTree.TopLevel) (requests : List Operation) :
    Except String String := do
  let some module := requests.head?.bind (·.modules.head?) | throw "expected at least one operation"
  if module != name && (← LocationUses.scan [(name, nodes)]).dependent then
    throw s!"the operation module `{module}` must name the input `{name}`, which uses import() or import.meta"
  return module

def runSource (promises : List CoreJS.HostPromise) (emptyMap : Bool) (path out work : System.FilePath)
    (requests : List Operation) (standIns : Bool) (maxImportDepth : Option Nat)
    (refusal : IO.Ref (Option LogRefusal)) (guarantees : ReportSink)
    (record : List LogRefusal → IO Unit) : IO Completion := do
  let parsed ← timedStage "parse" fun _ => loadModule path (collectConstructorOffsets := guarantees.frameMap.isSome)
  let some name := path.fileName | throw (IO.userError "expected an input filename")
  let entry ← IO.ofExcept
    (GraphModule.fromAST name parsed.program parsed.writtenImports parsed.constructorOffsets)
  let deps ← IO.ofExcept (entry.dependencies.mapError fun why => s!"{name}: {why}")
  let root := path.parent.getD "."
  let existing ← (requests.flatMap (·.targets)).filterM fun (target : String) => (root / target).pathExists
  let absentKeys := CoreJS.HostPromise.importMetaAbsentKeys promises
  let profile := CoreJS.HostProfile.openWorldReferences
  -- Without dependencies, the first operation's module names the input, as in annotated AST mode.
  let name ← if deps.isEmpty then IO.ofExcept (logicalEntry name entry.nodes requests) else pure name
  let entry := { entry with name }
  IO.ofExcept (EsmSplit.validateModulePaths [name])
  let files ← timedStage "discover" fun _ => discover entry deps root standIns (requests.flatMap (·.modules))
    absentKeys emptyMap guarantees.frameMap.isSome profile
  IO.ofExcept (Operation.checkEntry name requests)
  let initial ← IO.ofExcept (show Except String { s // GraphState.init promises name files = .ok s } from
    match GraphState.init promises name files with
    | .error why => .error why
    | .ok init => .ok ⟨init, rfl⟩)
  let ⟨graph, applied⟩ ← show IO { g // applyAll (·.apply · existing) initial.val requests = .ok g } from do
    match run : applyAll (·.apply · existing) initial.val requests with
    | .error why => ofLog refusal (.error why)
    | .ok state => return ⟨state, run⟩
  record []
  graph.report guarantees
  let verify (tree : Readback) (actual : Except String CoreJS.Program)
      (read : actual = .ok graph.checked.program)
      (decode : files.standIns = [] → GraphRealization.FullDecode files graph tree actual) :
      Except String (PLift ((files.standIns = [] → GraphRealization.Realized files initial.val graph requests tree) ∧
        graph.Readback true actual)) := do
    let .isTrue full := decEq files.standIns [] | throw "fully lowered input required"
    let ⟨sites⟩ ← GraphRealization.checkSites files initial.val graph tree full (decode full)
    let ⟨verified⟩ ← graph.checkReadback (placementOnly := true) read (by simp)
    return ⟨fun _ => sites.strict initial.property applied, verified⟩
  publishGraph guarantees graph files out work maxImportDepth none initial.val requests
    (fun tree _ => files.standIns = [] → GraphRealization.Realized files initial.val graph requests tree)
    verify (fun _ _ sites full => ⟨sites full, GraphState.applyAll_preservesPublicExports applied⟩)

end Debundle.Cli
end
