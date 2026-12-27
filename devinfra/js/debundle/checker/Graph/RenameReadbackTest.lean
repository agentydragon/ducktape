module

import Checker.Graph.Layout
import Checker.Graph.Transition
import Checker.Graph.Rename
import Checker.Graph.Emit
import CoreJS.Modules.ConstructedOutput
import ESTree.OutputCheck
import ESTree.Print
import NativeJS.Input

open Debundle.Request

open Debundle.Checker

-- Both bindings start at 1. Changing only the local side of an export
-- specifier preserves its public name and initial value but selects another cell.
private def check : Except String Unit := do
  let source := "let left = 1; let right = 1; export { left as selected, right as backup };"
  let parsed ← NativeJS.resolveSource source
  let file ← GraphModule.fromAST "entry.mjs" parsed.program (some parsed.writtenImports.toList)
  let input ← ({} : GraphInput).push file
  let initial ← LinkedGraph.init [] file.name input
  let moved ← (LinkedGraph.applyLayout initial
    { moves := [⟨file.name, "cells.mjs", [0, 1], []⟩], imports := [(file.name, ["cells.mjs"])] } []).mapError (·.reason)
  let requests : List RenameOperation :=
    [⟨"cells.mjs", "left", "temp"⟩, ⟨"cells.mjs", "temp", "current"⟩, ⟨"cells.mjs", "right", "other"⟩]
  let state ← requests.foldlM (fun s op => (s.rename (RenameFacts.ofNodes ·.nodes) op).mapError (·.reason)) moved
  let graph := state.checked
  let [part] := graph.parts | throw "expected one original module"
  let planned ← Debundle.Checker.GraphEmit.corePrograms graph.program graph.nodes source (some file.name) part.renames.display
  let original ← ESTree.OutputCheck.original source part.renames
  let mut files : ESTree.Files := ∅
  for (name, ast) in planned.toList do
    let text ← ESTree.Print.program original ast
    let read ← NativeJS.resolveSource text
    let verified ← ESTree.OutputCheck.compare original ast read.program
    files := files.insert name (restoreProgram part.renames.restore (· == "cells.mjs") name verified)
  discard <| CoreJS.ConstructedOutput.checkConstructedOutput files graph.program .openWorldReferences

  let some entry := planned.get? file.name | throw "missing entry"
  let text ← ESTree.Print.program original entry
  let changed := text.replace "current as selected" "other as selected"
  if changed == text then throw s!"missing renamed export in {text}"
  let edited ← NativeJS.resolveSource changed
  let .error reason := ESTree.OutputCheck.compare original entry edited.program |
    throw "accepted a retargeted export in the printed entry"
  unless reason.contains "module syntax differs" do throw reason
  -- Exercise the independent identity check even though the syntax check already refused.
  let restored := restoreProgram part.renames.restore (· == "cells.mjs") file.name edited.program
  let .error "reread output differs from the constructed CoreJS program" :=
      CoreJS.ConstructedOutput.checkConstructedOutput (files.insert file.name restored) graph.program .openWorldReferences |
    throw "expected a CoreJS identity mismatch for the retargeted export"

public def main : IO Unit := IO.ofExcept check
