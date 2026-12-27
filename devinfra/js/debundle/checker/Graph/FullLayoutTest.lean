module

import Checker.Startup.DeploymentStartup
import Checker.Graph.Layout
import Checker.Graph.Transition
import CoreJS.Machine.Basic
import NativeJS.Input

public section

open Debundle.Request

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

/-- A complete layout that rewrites an opaque stand-in's imports is refused.
The same moves with its original empty row and the final entry row are accepted. -/
private def atomicLayout : IO Unit := do
  let entry := "entry.mjs"
  let dep := "shared.mjs"
  let parsed ← IO.ofExcept (NativeJS.resolveSource
    "import './shared.mjs'; const a = 1; const b = a+1; const c = b+1; const d = c+1; export const total = d+1;")
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let provider ← IO.ofExcept (NativeJS.resolveSource "export const unit = 1;")
  let summary ← IO.ofExcept (ESTree.StandInSummary.summarize provider.program provider.writtenImports.toList)
  let (preview, _) ← IO.ofExcept (input.pushStandIn dep summary)
  let initial ← IO.ofExcept (LinkedGraph.init [] entry preview)
  let moves : List MoveOperation := [
    ⟨entry, "a.mjs", [1], []⟩,
    ⟨entry, "b.mjs", [2], ["a.mjs"]⟩,
    ⟨entry, "c.mjs", [3], ["b.mjs"]⟩,
    ⟨entry, "d.mjs", [4], ["c.mjs"]⟩,
  ]
  let .error refusal := LinkedGraph.applyLayout initial
      { moves := moves.take 3, imports := [
        { module := entry, requests := [dep, "c.mjs"] }, { module := dep, requests := ["a.mjs"] }] } [] |
    throw (IO.userError "rewrote the imports of an opaque stand-in")
  unless refusal.reason.contains "cannot rewrite the imports of an opaque stand-in" do
    throw (IO.userError refusal.reason)
  let next ← IO.ofExcept ((LinkedGraph.applyLayout initial
    { moves, imports := [
      { module := entry, requests := [dep, "d.mjs"] }, { module := dep, requests := [] }] } []).mapError (·.reason))
  unless next.layout.installed.evalOrder == [dep, "a.mjs", "b.mjs", "c.mjs", "d.mjs", entry] do
    throw (IO.userError "installed the wrong module order")
  let some part := next.parts.find? (·.standIn) | throw (IO.userError "lost the summarized source")
  unless part.file.name == dep && part.original.imports.isEmpty && part.declared[dep]? == some [] do
    throw (IO.userError "changed the summarized source's empty imports")

/-- Moving the last reader of first.mjs puts the second initializer first unless
the entry requests first.mjs explicitly. The provider stays opaque. -/
private def retainedProvider : IO Unit := do
  let entry := "entry.mjs"
  let dep := "shared.mjs"
  let parsed ← IO.ofExcept (NativeJS.resolveSource
    ("import { unit } from './shared.mjs'; " ++
     "const first = (console.log('first'), unit); const second = (console.log('second'), unit + 1); " ++
     "const third = first + 2; console.log('entry', second, third); export { third };"))
  let input ← IO.ofExcept (({} : GraphInput).push (← IO.ofExcept (GraphModule.fromAST entry parsed.program)))
  let provider ← IO.ofExcept (NativeJS.resolveSource "export const unit = 1;")
  let summary ← IO.ofExcept (ESTree.StandInSummary.summarize provider.program provider.writtenImports.toList)
  let (preview, _) ← IO.ofExcept (input.pushStandIn dep summary)
  let initial ← IO.ofExcept (LinkedGraph.init [] entry preview)
  let firstMove : MoveOperation := ⟨entry, "first.mjs", [1], [dep]⟩
  let secondMove : MoveOperation := ⟨entry, "second.mjs", [2], [dep]⟩
  let thirdMove : MoveOperation := ⟨entry, "third.mjs", [3], ["first.mjs"]⟩
  let moves := [
    firstMove,
    secondMove,
    thirdMove,
  ]
  let .error reordered := LinkedGraph.applyLayout initial
      { moves, imports := [{ module := entry, requests := [dep, "second.mjs", "third.mjs"] }] } [] |
    throw (IO.userError "accepted an order that schedules second.mjs before first.mjs")
  unless reordered.scheduleFailure.any (·.units.map (·.id) |>.isPerm [1, 2]) do throw (IO.userError reordered.reason)
  let order := [dep, "first.mjs", "second.mjs", "third.mjs"]
  let state ← IO.ofExcept ((LinkedGraph.applyLayout initial
    { moves, imports := [{ module := entry, requests := order }] } []).mapError (·.reason))
  let some main := state.layout.installed.find entry | throw (IO.userError "missing entry")
  let some firstImport := main.imports.find? (·.source == "first.mjs") | throw (IO.userError "lost the retained request")
  unless firstImport.names.isEmpty && state.layout.installed.evalOrder ==
      [dep, "first.mjs", "second.mjs", "third.mjs", entry] do
    throw (IO.userError "expected the retained request to restore effect order")
  let .error refused := LinkedGraph.applyLayout initial
      { moves := [⟨dep, "bad.mjs", [0], []⟩], imports := [] } []
    | throw (IO.userError "moved from the summarized provider")
  unless refused.reason.contains "opaque stand-in" do throw (IO.userError refused.reason)

/-- File-local ordinal zero in two sources becomes two different graph IDs. -/
private def overlappingFileOrdinals : IO Unit := do
  let entry := "entry.mjs"
  let other := "other.mjs"
  let firstParsed ← IO.ofExcept (NativeJS.resolveSource "const first = 1;")
  let secondParsed ← IO.ofExcept (NativeJS.resolveSource "const second = 2;")
  let input ← IO.ofExcept (({} : GraphInput).push (← IO.ofExcept (GraphModule.fromAST entry firstParsed.program)))
  let input ← IO.ofExcept (input.push (← IO.ofExcept (GraphModule.fromAST other secondParsed.program)))
  let #[first, second] := input.files | throw (IO.userError "expected two source files")
  let [(firstId, _)] := first.original.body | throw (IO.userError "expected first statement")
  let [(secondId, _)] := second.original.body | throw (IO.userError "expected second statement")
  let firstBase := GraphUnitId.ofNat 0
  let otherBase := firstBase.advance first.source.nodes.size
  unless firstId != secondId && firstId == (firstBase.forOrdinal 0).toNat &&
      secondId == (otherBase.forOrdinal 0).toNat do
    throw (IO.userError "overlapping file ordinals were conflated in graph-wide move units")

private def decode (input : GraphInput) (name source : String) : Except String GraphInput := do
  let parsed ← NativeJS.resolveSource source
  input.push (← GraphModule.fromAST name parsed.program (some parsed.writtenImports.toList))

/-- A summarized provider can consist entirely of concrete field helper
rows. Adding a fully decoded dependency afterwards must keep the marker. -/
private def providerOrigin (source : String) (selective : Bool) : IO Unit := do
  let entry := "entry.mjs"
  let dep := "helper.mjs"
  let input ← IO.ofExcept (decode {} entry
    "import { field } from './helper.mjs'; import './tail.mjs'; export { field };")
  let parsed ← IO.ofExcept (NativeJS.resolveSource source)
  let summary ← IO.ofExcept (ESTree.StandInSummary.summarize parsed.program parsed.writtenImports.toList)
  let tail ← IO.ofExcept (NativeJS.resolveSource "export const after = 2;")
  let file ← IO.ofExcept (GraphModule.fromAST "tail.mjs" tail.program)
  let promises := [HostPromise.intrinsic .objectDefineProperty]
  let deployment : WindowDeployment := { window := {}, startup := {}, checkStartup := true, json := .null }
  match added : input.pushStandIn dep summary with
  | .error why => throw (IO.userError why)
  | .ok (preview, _) =>
    match rest : [file].foldlM GraphInput.push preview with
    | .error why => throw (IO.userError why)
    | .ok discovered =>
      match initialized : LinkedGraph.init promises entry discovered with
      | .error why => throw (IO.userError why)
      | .ok state =>
        have _flag := LinkedGraph.init_standIn added rest initialized
        let some provider := state.installed.find dep | throw (IO.userError "missing provider")
        match selective, provider.body with
        | true, [(_, .decl _ _ (.get _ _)), (_, .decl _ _ (.func _)), (_, .decl _ _ (.func _))] => pure ()
        | false, [(_, .opaque ..)] => pure ()
        | _, _ => throw (IO.userError "unexpected summarized provider shape")
        let checked ← IO.ofExcept ((state.applyLayout ⟨[], []⟩ []).mapError (·.reason))
        let .error reason := checked.checkDeploymentStartup deployment
          | throw (IO.userError "certified a summarized provider")
        unless reason == "deployment startup requires a fully lowered graph" do throw (IO.userError reason)
  let provider ← IO.ofExcept (GraphModule.fromAST dep parsed.program)
  let full ← IO.ofExcept (input.push provider)
  let state ← IO.ofExcept (LinkedGraph.init promises entry (← IO.ofExcept (full.push file)))
  let checked ← IO.ofExcept ((state.applyLayout ⟨[], []⟩ []).mapError (·.reason))
  let _ ← IO.ofExcept (checked.checkDeploymentStartup deployment)

/-- Initialization validates source identities and paths directly, and reports
unresolved entry exports before a no-move layout can be certified. -/
private def initValidation : IO Unit := do
  let entry := "entry.mjs"
  let input ← IO.ofExcept (decode {} entry "const unused = 0; const value = 1; export { value };")
  let some lowered := input.files[0]? | throw (IO.userError "missing source module")
  let file := lowered.source
  let original := lowered.original
  let sites := lowered.templateSites
  let badId : GraphInput := { input with
    files := #[{ source := file, original := { original with
      body := original.body.map fun (_, stmt) => (100, stmt) }, templateSites := sites }] }
  let .error badIdRefusal := LinkedGraph.init [] entry badId |
    throw (IO.userError "accepted a source unit outside its graph identity range")
  unless badIdRefusal == "placement: invalid original unit 100 in entry.mjs" do
    throw (IO.userError badIdRefusal)
  let duplicateIds : GraphInput := { input with
    files := #[{ source := file, original := { original with
      body := original.body.map fun (_, stmt) => (0, stmt) }, templateSites := sites }] }
  let .error duplicateRefusal := LinkedGraph.init [] entry duplicateIds |
    throw (IO.userError "accepted duplicate source unit identities")
  unless duplicateRefusal == "placement: invalid original unit 0 in entry.mjs" do
    throw (IO.userError duplicateRefusal)
  let unsafeInput ← IO.ofExcept (decode {} "../escape.mjs" "export const value = 1;")
  let .error pathRefusal := LinkedGraph.init [] "../escape.mjs" unsafeInput |
    throw (IO.userError "accepted a path outside the graph namespace")
  unless pathRefusal == "placement: expected only file and host modules before template installation" do
    throw (IO.userError pathRefusal)
  let validExports ← IO.ofExcept (decode {} entry "export const value = 1;")
  let some exportLowered := validExports.files[0]? | throw (IO.userError "missing export module")
  let unresolved : GraphInput := { validExports with
    files := #[{ exportLowered with
      original := { exportLowered.original with
        exports := exportLowered.original.exports ++ [{ publicName := "missing", localName := "missing" }] } }] }
  let .error exportRefusal := LinkedGraph.init [] entry unresolved |
    throw (IO.userError "accepted an unresolved entry export")
  unless exportRefusal == "unresolved entry exports" do throw (IO.userError exportRefusal)

/-- An expression the lowering refuses (an array hole beside a spread) refuses decoding when initialization needs it.
The same expression in an exported function can survive startup as a deferred body. -/
def main : IO Unit := do
  let entry := "entry.mjs"
  let dep := "provider.mjs"
  let input ← IO.ofExcept (decode {} entry
    "import { later } from './provider.mjs'; const x = 3; export { later }; export const result = x;")
  let .error refusal := decode input dep "const n = [, ...[]]; export function later() { return n; }"
    | throw (IO.userError "decoded the eager array hole")
  unless refusal == "provider.mjs: statement 0: unsupported array hole" do throw (IO.userError refusal)
  let full ← IO.ofExcept (decode input dep "export function later() { return [, ...[]]; }")
  let initial ← IO.ofExcept (LinkedGraph.init [] entry full)
  let moved ← IO.ofExcept ((LinkedGraph.applyLayout initial
    { moves := [⟨entry, "worker.mjs", [1], []⟩],
      imports := [{ module := entry, requests := [dep, "worker.mjs"] }] } []).mapError (·.reason))
  let deployment : WindowDeployment := { window := {}, startup := {}, checkStartup := true, json := .null }
  match accepted : moved.checkDeploymentStartup deployment with
  | .error why => throw (IO.userError why)
  | .ok startup =>
    have ⟨_empty, same⟩ := GraphState.checkDeploymentStartup_fullLayout accepted
    have _installed : LinkedInput.installTemplates moved.checked.program moved.templates =
        .ok moved.layout.installed := startup.installed.trans (congrArg Except.ok same)
    for p in [initial.installed, startup.candidate] do
      let some names := exports World.probe p | throw (IO.userError "missing exports")
      let some addr := names.lookup "later" | throw (IO.userError "lost the function")
      let .ok () final := Machine.runProgram World.probe [] 32 p | throw (IO.userError "startup failed")
      let .ok fn s := readCell addr final | throw (IO.userError "uninitialized export")
      let .unknown (.model reason) _ := Machine.call 32 fn .undef [] s
        | throw (IO.userError "unexpected outcome from the deferred function")
      unless reason.contains "unsupported array hole" do throw (IO.userError reason)
  providerOrigin ("const define = Object.defineProperty; " ++
    "const write = (o,k,v) => k in o ? define(o,k,{value:v}) : o[k] = v; " ++
    "const field = (o,k,v) => (write(o,k,v), v); export { field };") true
  providerOrigin "export const field = 1;" false
  retainedProvider
  atomicLayout
  overlappingFileOrdinals
  initValidation

end
