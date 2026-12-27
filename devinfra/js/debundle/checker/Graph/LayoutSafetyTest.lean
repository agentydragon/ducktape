module

import Checker.Graph.Layout
import Checker.Graph.Transition
import NativeJS.Input

open Debundle.Request

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

private def entry := "entry.mjs"
private def moves : List MoveOperation :=
  [⟨entry, "a.mjs", [0], []⟩, ⟨entry, "b.mjs", [1], []⟩]

private def layout (imports : List String) : Layout :=
  { moves, imports := [(entry, imports)] }

public def main : IO Unit := do
  let parsed ← IO.ofExcept (NativeJS.resolveSource
    "const a = missingA; const b = missingB; export const sum = a + b;")
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let state ← IO.ofExcept (LinkedGraph.init [] entry input)
  -- Changing only the two requests changes which unbound read can throw first.
  for reversed in [false, true] do
    let names := if reversed then ["b.mjs", "a.mjs"] else ["a.mjs", "b.mjs"]
    match reversed, LinkedGraph.applyLayout state (layout names) [] with
    | false, .ok next =>
      let [part] := next.parts.toList | throw (IO.userError "expected one source file")
      unless part.file.name == entry && part.declared[entry]? == some names do
        throw (IO.userError "lost the source or its effective declaration")
      for move in moves do
        let some owner := part.modules.find? (·.name == move.target)
          | throw (IO.userError s!"missing owner {move.target}")
        unless owner.body.map Prod.fst == move.units && part.declared[move.target]? == some [] do
          throw (IO.userError s!"wrong units or imports for {move.target}")
      let some root := next.layout.installed.find entry | throw (IO.userError "missing entry")
      unless (root.imports.map (·.source)).eraseDups == names do
        throw (IO.userError "installed the wrong requests")
    | true, .error why =>
      unless why.scheduleFailure.any (·.units.map (·.id) |>.isPerm [0, 1]) do
        throw (IO.userError s!"unexpected refusal: {why.reason}")
    | _, _ => throw (IO.userError "wrong motion verdict")
  let .error duplicate := LinkedGraph.applyLayout state
      { moves, imports := [(entry, ["a.mjs", "b.mjs"]), (entry, [])] } []
    | throw (IO.userError "accepted two rows for the entry")
  unless duplicate.reason == "entry.mjs: duplicate imports row" do throw (IO.userError duplicate.reason)
  let .error absent := LinkedGraph.applyLayout state { moves, imports := [] } []
    | throw (IO.userError "accepted an omitted entry row")
  unless absent.phase == .planning [1] && absent.implicated == some [1] &&
      absent.reason == "move 1: entry.mjs: missing declared imports" do
    throw (IO.userError absent.reason)
  let .error why := LinkedGraph.applyLayout state (layout []) []
    | throw (IO.userError "repaired an explicit empty request list")
  unless why.phase == .checking none &&
      why.reason == "entry.mjs: imports: missing a.mjs (read by units [2]); imports: missing b.mjs (read by units [2])" do
    throw (IO.userError why.reason)
