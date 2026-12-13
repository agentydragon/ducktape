module

import Operations.Graph
import Operations.Rename
import EsmSplit.CoreJS.ConstructedOutput
import EsmSplit.ESTree.OutputCheck
import EsmSplit.ESTree.Print
import EsmSplit.ESTreeEmit
import NativeJs.Input

open EsmSplit.Approaches.Operations

-- Both bindings start at 1. Changing only the local side of an export
-- specifier preserves its public name and initial value but selects another cell.
private def check : Except String Unit := do
  let source := "let left = 1; let right = 1; function handler() { return left; } " ++
    "export { left as selected, right as backup, handler };"
  let parsed ← NativeJs.resolveSource source
  let file ← GraphModule.fromAST "entry.mjs" parsed.program (some parsed.writtenImports.toList)
  let input ← ({} : GraphInput).push file
  let initial ← GraphState.init [] file.name input
  let moved ← (initial.apply (.move ⟨file.name, "cells.mjs", [0, 1, 2], .declared []⟩) []).mapError (·.reason)
  let requests : List RenameOperation :=
    [⟨"cells.mjs", "left", "temp"⟩, ⟨"cells.mjs", "temp", "current"⟩, ⟨"cells.mjs", "right", "other"⟩]
  let state ← requests.foldlM (fun s op => (s.rename (RenameFacts.ofNodes ·.nodes) op).mapError (·.reason)) moved
  let graph := state.checked
  let [part] := graph.parts | throw "expected one original module"
  let planned ← EsmSplit.ESTreeEmit.corePrograms graph.program graph.nodes source (some file.name) part.renames.display
  let original ← ESTree.OutputCheck.original source part.renames
  let mut files : ESTree.Files := ∅
  for (name, ast) in planned.toList do
    let text ← ESTree.Print.program original ast
    let read ← NativeJs.resolveSource text
    let verified ← ESTree.OutputCheck.compare original ast read.program
    files := files.insert name (restoreProgram part.renames.restore (· == "cells.mjs") name verified)
  discard <| CoreJS.ConstructedOutput.checkConstructedOutput files graph.program .openWorldReferences

  -- Rename the function while preserving both its captured cell and the
  -- public export. Its observable name changes despite the alias.
  let some cells := planned.get? "cells.mjs" | throw "missing cells"
  let printed ← ESTree.Print.program original cells
  unless printed.contains "function handler()" && printed.contains "return current;" do
    throw s!"unexpected callable in {printed}"
  let changed := (printed.replace "function handler()" "function processItem()").replace
    "handler" "processItem as handler"
  unless changed.contains "processItem as handler" do throw s!"missing handler export in {printed}"
  let renamed ← NativeJs.resolveSource changed
  let .error reason := ESTree.OutputCheck.compare original cells renamed.program |
    throw "accepted a changed function name in the printed worker"
  unless reason.contains "module syntax differs" do throw reason

  let some entry := planned.get? file.name | throw "missing entry"
  let text ← ESTree.Print.program original entry
  let changed := text.replace "current as selected" "other as selected"
  if changed == text then throw s!"missing renamed export in {text}"
  let edited ← NativeJs.resolveSource changed
  let .error reason := ESTree.OutputCheck.compare original entry edited.program |
    throw "accepted a retargeted export in the printed entry"
  unless reason.contains "module syntax differs" do throw reason
  -- Exercise the independent identity check even though the syntax check already refused.
  let restored := restoreProgram part.renames.restore (· == "cells.mjs") file.name edited.program
  let .error "reread output differs from the constructed CoreJS program" :=
      CoreJS.ConstructedOutput.checkConstructedOutput (files.insert file.name restored) graph.program .openWorldReferences |
    throw "expected a CoreJS identity mismatch for the retargeted export"

public def main : IO Unit := IO.ofExcept check
