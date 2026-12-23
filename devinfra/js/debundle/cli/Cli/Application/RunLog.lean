module

import Cli.Application.Profile
public import Cli.Application.PublishGraph
public import Checker.Discover
public import Checker.Ordered.Delivery
public import Checker.Registration.Replay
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

/-- Keep the original coordinates and the strict replay of exactly the
accepted operations. A refused rename must never affect the site scan. -/
structure CheckedLog (context : CheckContext) (ps : List CoreJS.HostPromise) (entry : String)
    (input : GraphInput) (requests : List Operation) (existing : List String)
    (keepGoing : Bool) (expected : Option (List Nat)) where
  initial : GraphState
  graph : ReportedGraph context
  refused : List LogRefusal
  initialized : GraphState.init ps entry input = .ok initial
  applied : applyAll (·.apply · existing) initial
    (if keepGoing then acceptedOperations requests refused else requests) = .ok graph.val
  partialRun : keepGoing = true → OrderedDelivery.Ran ps entry input requests existing refused graph.val ∧
    ∀ ids, expected = some ids → OrderedDelivery.Pinned requests refused ids

def checkedGraphLog (promises : List CoreJS.HostPromise) (entry : String) (input : GraphInput)
    (requests : List Operation) (existing : List String) (keepGoing : Bool) (refusal : IO.Ref (Option LogRefusal))
    (guarantees : ReportSink) (record : List LogRefusal → IO Unit := fun _ => pure ())
    (expected : Option (List Nat) := none) :
    IO (CheckedLog guarantees.toCheckContext promises entry input requests existing keepGoing expected) := do
  IO.ofExcept (Operation.checkEntry entry requests)
  let start ← timedStage "link" fun _ => IO.ofExcept (show Except String { s // GraphState.init promises entry input = .ok s } from
    match GraphState.init promises entry input with
    | .error why => .error why
    | .ok init => .ok ⟨init, rfl⟩)
  if partialLog : keepGoing then
    match run : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (start.val, #[]) requests with
    | ((state, levels), refused) =>
      -- Preserve the decisions even if pinning or startup subsequently fails.
      record refused
      let requireAccepted : IO Unit := do
        if !refused.isEmpty && refused.length == requests.length then
          throw (IO.userError "every operation was refused")
      let ⟨pinned⟩ ← show IO (PLift (∀ ids, expected = some ids →
          OrderedDelivery.Pinned requests refused ids)) from do
        match chosen : expected with
        | none => return ⟨by simp [chosen]⟩
        | some ids =>
          requireAccepted
          let ⟨proof⟩ ← IO.ofExcept (OrderedDelivery.pin requests refused ids)
          return ⟨by intro other eq; cases Option.some.inj (chosen.symm.trans eq); exact proof⟩
      let ⟨report, source⟩ ← timedStage "startup" fun _ => state.report guarantees (numberLevels (acceptedNumbers requests.length refused) levels)
      if expected.isNone then requireAccepted
      return ⟨start.val, ⟨state, report, source⟩, refused, start.property,
        by rw [if_pos partialLog]; exact GraphState.applyKeepGoing_accepted run,
        fun _ => ⟨⟨start.val, levels, start.property, run⟩, pinned⟩⟩
  else
    match run : applyAll (leveled (·.layout.strength) (·.apply · existing)) (start.val, #[]) requests with
    | .error why => ofLog refusal guarantees.finding (.error why)
    | .ok (state, levels) =>
      record []
      let ⟨report, source⟩ ← timedStage "startup" fun _ => state.report guarantees (numberLevels (acceptedNumbers requests.length ([] : List LogRefusal)) levels)
      return ⟨start.val, ⟨state, report, source⟩, [], start.property,
        by rw [if_neg partialLog]; exact GraphState.applyAll_accepted run,
        fun h => False.elim (partialLog h)⟩

/-- `record` receives the refused operations once all are checked, before
anything is published. Without `keepGoing`, `refusal` receives the refusal. -/
def runSource (promises : List CoreJS.HostPromise) (emptyMap : Bool) (path out work : System.FilePath)
    (requests : List Operation) (standIns keepGoing : Bool) (maxImportDepth : Option Nat)
    (refusal : IO.Ref (Option LogRefusal)) (guarantees : ReportSink)
    (record : List LogRefusal → IO Unit) (expected : Option (List Nat)) : IO (Completion guarantees.toCheckContext true) := do
  let parsed ← timedStage "parse" fun _ => loadModule path (collectConstructorOffsets := guarantees.frameMap.isSome)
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
    absentKeys emptyMap guarantees.frameMap.isSome profile
  -- A later move or batch can restore the original order. Only the last
  -- layout must be exact; renames preserve the current proof.
  let exactAt := if guarantees.exactFinal && !keepGoing then
    requests.countP (fun op => !(op matches .rename ..)) else 0
  let files := { files with exactAt }
  let ⟨initial, graph, refused, initialized, applied, partialRun⟩ ←
    timedStage "log" fun _ => checkedGraphLog promises name files requests existing keepGoing refusal guarantees record expected
  let accepted := if keepGoing then acceptedOperations requests refused else requests
  have strict : OrderedDelivery.Accepted promises name files requests existing keepGoing graph.val := by
    intro atomic
    exact ⟨initial, initialized, by simpa only [atomic, Bool.false_eq_true, ↓reduceIte] using applied⟩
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
    let ⟨verified⟩ ← graph.val.checkReadback read report.matched
    pure (PLift.up (And.intro sites verified))
  let publish (delivery : ∀ {spec}, RegistrationConfig.Checked graph.val spec → Except String CoreJS.Program → Prop)
      (delivered : ∀ {spec} (v : RegistrationConfig.Checked graph.val spec) {actual},
        graph.val.Readback false actual → delivery v actual) := publishGraph guarantees graph files out work maxImportDepth none initial accepted
    (fun tree _ => files.standIns = [] → GraphRealization.Realized files initial graph.val accepted tree)
    verify (fun _ _ sites full => ⟨sites full, GraphState.applyAll_preservesPublicExports applied⟩) delivery delivered
  if selected : expected.isSome then
    if h : keepGoing then
      let ids := expected.get selected
      let ⟨ran, agreed⟩ := partialRun h
      let pinned := agreed ids (Option.some_get selected).symm
      return ← publish
        (delivery := RegistrationConfig.Checked.Replayed promises name files requests existing refused ids)
        (delivered := fun {_} v {_} read => RegistrationConfig.Checked.replayed ran pinned v read)
    else throw (IO.userError "accepted callback IDs require --keep-going")
  publish
    (delivery := RegistrationConfig.Checked.PublishedLog promises name files requests existing keepGoing)
    (delivered := fun {_} v {_} read => RegistrationConfig.Checked.published strict v read)

end Debundle.Cli

end
