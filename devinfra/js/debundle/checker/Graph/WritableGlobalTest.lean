module

import CoreJS.Modules.ConstructedOutput
import CoreJS.Modules.LinkedInput
import ESTree.Units
import NativeJS.Input
import Checker.Graph.Layout
import Checker.Graph.Transition
import Checker.Startup.Reference

open Debundle.Request

open CoreJS CoreJS.LinkedBehavior SplitPlan Debundle.Checker

private def readOutput (dir : String) : IO ESTree.Files := do
  let mut files : ESTree.Files := ∅
  for name in ["entry.mjs", "main/saved.mjs"] do
    let source ← IO.FS.readFile (System.FilePath.mk dir / name)
    let read ← IO.ofExcept (NativeJS.resolveSource source)
    files := files.insert name read.program
  return files

/-- Recheck the CLI's actual split. Require a CoreJS mismatch for each
mutated graph and for a change of readback profile. -/
public def main (args : List String) : IO Unit := do
  let file :: out :: mutants := args | throw (IO.userError "expected source and output directory")
  let text ← IO.FS.readFile file
  let parsed ← IO.ofExcept (NativeJS.resolveSource text)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let nodes := file.nodes
  let input ← IO.ofExcept (({ profile := .standaloneECMAScript } : GraphInput).push file)
  let state ← IO.ofExcept (LinkedGraph.init [] "entry.mjs" input)
  let move (id : Nat) : MoveOperation :=
    { source := "entry.mjs", target := "main/saved.mjs", units := [FileUnitOrdinal.ofNat id], importOrder := [] }
  let moved ← IO.ofExcept ((LinkedGraph.applyLayout state
    { moves := [move 0], imports := [{ module := "entry.mjs", requests := ["main/saved.mjs"] }] } []).mapError (·.reason))
  unless (moved.checked.program.find "main/saved.mjs").map (fun m => m.body.map Prod.fst) == some [0] do
    throw (IO.userError "the saved constructor did not move")
  let files ← readOutput out
  let check files profile := ConstructedOutput.checkConstructedOutput files moved.checked.program profile
    (some (.single "entry.mjs" nodes)) ["entry.mjs"]
  discard <| IO.ofExcept (check files .standaloneECMAScript)
  let .error "reread output differs from the constructed CoreJS program" := check files .openWorldReferences
    | throw (IO.userError "expected a CoreJS identity mismatch with open-world readback")
  for dir in mutants do
    let .error "reread output differs from the constructed CoreJS program" :=
        check (← readOutput dir) .standaloneECMAScript
      | throw (IO.userError s!"expected a CoreJS identity mismatch for {dir}")
  for program in [state.installed, moved.layout.installed] do
    let link ← IO.ofExcept (checkLink program)
    let run := ReferenceRun.of link []
    discard <| IO.ofExcept run.certificate
  let .error refusal := LinkedGraph.applyLayout state
      { moves := [move 4], imports := [{ module := "entry.mjs", requests := ["main/saved.mjs"] }] } []
    | throw (IO.userError "accepted a fresh lookup ahead of the callback")
  let some failure := refusal.scheduleFailure | throw (IO.userError refusal.reason)
  unless failure.units.any (·.id == 4) do
    throw (IO.userError s!"expected the fresh lookup to be refused: {refusal.reason}")
