module

import Checker.Deployment.Startup
import Checker.Graph
import EsmSplit.CoreJS.Machine.Machine
import NativeJs.Input

public section

open Debundle.Request

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

/-- A declared batch splits the first two initializers. A request to
rewrite the stand-in's imports fails between the batch and two phases. -/
private def retainedLog : IO Unit := do
  let entry := "entry.mjs"
  let dep := "shared.mjs"
  let parsed ← IO.ofExcept (NativeJs.resolveSource
    "import './shared.mjs'; const a = 1; const b = a+1; const c = b+1; const d = c+1; export const total = d+1;")
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let provider ← IO.ofExcept (NativeJs.resolveSource "export const unit = 1;")
  let summary ← IO.ofExcept (ESTree.StandInSummary.summarize provider.program provider.writtenImports.toList)
  let (preview, _) ← IO.ofExcept (input.pushStandIn dep summary)
  let initial ← IO.ofExcept (GraphState.init [] entry preview)
  let batch := Operation.batch [⟨entry, "a.mjs", [1], .declared []⟩,
    ⟨entry, "b.mjs", [2], .declared ["a.mjs"]⟩] [(entry, [dep, "b.mjs"]), (dep, [])]
  -- The phases can reuse c.mjs only if the failed batch leaves it free.
  let rewrite := Operation.batch [⟨entry, "c.mjs", [3], .declared ["b.mjs"]⟩]
    [(entry, [dep, "c.mjs"]), (dep, ["a.mjs"])]
  -- Reuse the stand-in's original empty row, without redeclaring it after the refusal.
  let phases := Operation.batch [⟨entry, "c.mjs", [3], .declared ["b.mjs"]⟩,
    ⟨entry, "d.mjs", [4], .declared ["c.mjs"]⟩] [(entry, [dep, "d.mjs"])] .preserve
  match run : applyKeepGoing (·.apply · []) initial [batch, rewrite, phases] with
  | (next, [bad]) =>
    have _sources := GraphState.applyKeepGoing_sources run
    unless bad.operation == 2 && bad.refusal.reason.contains "cannot rewrite the imports of an opaque stand-in" do
      throw (IO.userError (toString bad))
    unless next.layout.installed.evalOrder ==
        [dep, "a.mjs", "b.mjs", "c.mjs", "d.mjs", entry] do
      throw (IO.userError "lost an accepted placement from the log")
    let some part := next.parts.find? (·.standIn) | throw (IO.userError "lost the summarized source")
    unless part.file.name == dep && part.original.imports.isEmpty && part.declared[dep]? == some [] do
      throw (IO.userError "the refused declaration leaked into the retained graph")
  | (_, bad) => throw (IO.userError s!"unexpected refusals: {bad.map toString}")

/-- Moving the last reader of first.mjs puts the second log first unless
the entry requests first.mjs explicitly. The provider stays opaque. -/
private def retainedProvider : IO Unit := do
  let entry := "entry.mjs"
  let dep := "shared.mjs"
  let parsed ← IO.ofExcept (NativeJs.resolveSource
    ("import { unit } from './shared.mjs'; " ++
     "const first = (console.log('first'), unit); const second = (console.log('second'), unit + 1); " ++
     "const third = first + 2; console.log('entry', second, third); export { third };"))
  let input ← IO.ofExcept (({} : GraphInput).push (← IO.ofExcept (GraphModule.fromAST entry parsed.program)))
  let provider ← IO.ofExcept (NativeJs.resolveSource "export const unit = 1;")
  let summary ← IO.ofExcept (ESTree.StandInSummary.summarize provider.program provider.writtenImports.toList)
  let (preview, _) ← IO.ofExcept (input.pushStandIn dep summary)
  let mut state ← IO.ofExcept (GraphState.init [] entry preview)
  for (target, ordinal) in [("first.mjs", 1), ("second.mjs", 2)] do
    let request : MoveOperation := ⟨entry, target, [ordinal], .declared [dep]⟩
    match accepted : state.apply (.move request) [] with
    | .error refusal => throw (IO.userError refusal.reason)
    | .ok next =>
      have _rows := GraphState.apply_move_sources accepted
      state := next
  let third : MoveOperation := ⟨entry, "third.mjs", [3], .declared ["first.mjs"]⟩
  let .error reordered := state.apply (.move third) []
    | throw (IO.userError "silently kept the entry's request for first.mjs")
  unless reordered.scheduleFailure.any (·.units.map (·.id) |>.isPerm [1, 2]) do throw (IO.userError reordered.reason)
  let order := [dep, "first.mjs", "second.mjs", "third.mjs"]
  state ← IO.ofExcept ((state.apply (.batch [third] [(entry, order)]) []).mapError (·.reason))
  let some main := state.layout.installed.find entry | throw (IO.userError "missing entry")
  let some first := main.imports.find? (·.source == "first.mjs") | throw (IO.userError "lost the retained request")
  unless first.names.isEmpty && state.layout.installed.evalOrder ==
      [dep, "first.mjs", "second.mjs", "third.mjs", entry] do
    throw (IO.userError "expected the retained request to restore effect order")
  let .error refused := state.apply (.move ⟨dep, "bad.mjs", [0], .exact []⟩) []
    | throw (IO.userError "moved from the summarized provider after the declared batch")
  unless refused.reason.contains "opaque stand-in" do throw (IO.userError refused.reason)

private def decode (input : GraphInput) (name source : String) : Except String GraphInput := do
  let parsed ← NativeJs.resolveSource source
  input.push (← GraphModule.fromAST name parsed.program (some parsed.writtenImports.toList))

/-- A summarized provider can consist entirely of concrete field helper
rows. Adding a fully decoded dependency afterwards must keep the marker. -/
private def providerOrigin (source : String) (selective : Bool) : IO Unit := do
  let entry := "entry.mjs"
  let dep := "helper.mjs"
  let input ← IO.ofExcept (decode {} entry
    "import { field } from './helper.mjs'; import './tail.mjs'; export { field };")
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let summary ← IO.ofExcept (ESTree.StandInSummary.summarize parsed.program parsed.writtenImports.toList)
  let tail ← IO.ofExcept (NativeJs.resolveSource "export const after = 2;")
  let file ← IO.ofExcept (GraphModule.fromAST "tail.mjs" tail.program)
  let promises := [HostPromise.intrinsic .objectDefineProperty]
  let deployment : WindowDeployment := { window := {}, startup := {}, checkStartup := true, json := .null }
  match added : input.pushStandIn dep summary with
  | .error why => throw (IO.userError why)
  | .ok (preview, _) =>
    match rest : [file].foldlM GraphInput.push preview with
    | .error why => throw (IO.userError why)
    | .ok discovered =>
      match initialized : GraphState.init promises entry discovered with
      | .error why => throw (IO.userError why)
      | .ok state =>
        have _flag := GraphState.init_standIn added rest initialized
        let some provider := state.installed.find dep | throw (IO.userError "missing provider")
        match selective, provider.body with
        | true, [(_, .decl _ _ (.get _ _)), (_, .decl _ _ (.func _)), (_, .decl _ _ (.func _))] => pure ()
        | false, [(_, .opaque ..)] => pure ()
        | _, _ => throw (IO.userError "unexpected summarized provider shape")
        let .error reason := state.checkDeploymentStartup deployment
          | throw (IO.userError "certified a summarized provider")
        unless reason == "deployment startup requires a fully lowered graph" do throw (IO.userError reason)
  let provider ← IO.ofExcept (GraphModule.fromAST dep parsed.program)
  let full ← IO.ofExcept (input.push provider)
  let state ← IO.ofExcept (GraphState.init promises entry (← IO.ofExcept (full.push file)))
  let _ ← IO.ofExcept (state.checkDeploymentStartup deployment)

/-- An expression the lowering refuses (an array hole beside a spread) makes its declaration unknown code, which
deployment startup cannot run.
The same expression in an exported function can survive startup as a deferred body. -/
def main : IO Unit := do
  let entry := "entry.mjs"
  let dep := "provider.mjs"
  let input ← IO.ofExcept (decode {} entry
    "import { later } from './provider.mjs'; const x = 3; export { later }; export const result = x;")
  let deployment : WindowDeployment := { window := {}, startup := {}, checkStartup := true, json := .null }
  let eager ← IO.ofExcept (decode input dep "const n = [, ...[]]; export function later() { return n; }")
  let eagerState ← IO.ofExcept (GraphState.init [] entry eager)
  let some provider := eagerState.installed.find dep | throw (IO.userError "missing provider")
  let (_, .opaque ..) :: _ := provider.body | throw (IO.userError "lowered the eager array hole")
  let .error _ := eagerState.checkDeploymentStartup deployment
    | throw (IO.userError "certified startup through unknown code")
  let full ← IO.ofExcept (decode input dep "export function later() { return [, ...[]]; }")
  let initial ← IO.ofExcept (GraphState.init [] entry full)
  let request := Operation.move ⟨entry, "worker.mjs", [1], .exact []⟩
  let moved ← IO.ofExcept ((initial.apply request []).mapError (·.reason))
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
  retainedLog

end
