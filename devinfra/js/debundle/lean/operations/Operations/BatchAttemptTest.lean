module

import Operations.Graph
import EsmSplit.CoreJS.SyntaxMatch
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def entry := "entry.mjs"
private def moves : List MoveOperation :=
  [⟨entry, "a.mjs", [0], .declared []⟩, ⟨entry, "b.mjs", [1], .declared []⟩]

public def main : IO Unit := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource
    "const a = missingA; const b = missingB; export const sum = a + b;")
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let state ← IO.ofExcept (GraphState.init [] entry input)
  -- Changing only the two requests changes which unbound read can throw first.
  for reversed in [false, true] do
    let names := if reversed then ["b.mjs", "a.mjs"] else ["a.mjs", "b.mjs"]
    let imports := [(entry, names)]
    match h : state.inspectBatch [] moves imports .checked false with
    | .error why => throw (IO.userError why.reason)
    | .ok attempt =>
      have ⟨_installed, _placed, _same⟩ := GraphState.inspectBatch_checked h
      let some root := attempt.candidate.find entry | throw (IO.userError "missing entry")
      unless (root.imports.map (·.source)).eraseDups == names do
        throw (IO.userError "inspected the wrong requests")
      let old := state.apply (.batch moves imports) []
      match reversed, attempt.resume.get, old with
      | false, .ok strength, .ok next =>
        unless strength == next.layout.strength &&
            (SyntaxMatch.programEq attempt.candidate next.layout.installed).isSome do
          throw (IO.userError "accepted a different installation")
      | true, .error why, .error refused =>
        unless why.scheduleFailure.isSome && why.reason == refused.reason do
          throw (IO.userError s!"unexpected refusal: {why.reason}")
      | _, _, _ => throw (IO.userError "wrong motion verdict")
  let .error why := state.inspectBatch [] moves [(entry, [])] .checked false
    | throw (IO.userError "repaired an explicit empty request list")
  unless why.reason == "entry.mjs: imports: missing a.mjs (read by units [2])" do
    throw (IO.userError why.reason)
