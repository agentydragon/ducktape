module

import EsmSplit.CoreJS.ConstructedOutput
import EsmSplit.CoreJS.LinkedInput
import EsmSplit.ESTreeUnits
import NativeJs.Input
import Operations.Move
import Operations.Reference

open CoreJS CoreJS.LinkedBehavior EsmSplit EsmSplit.Approaches.Operations

/-- Recheck the CLI's actual split. Changing only the readback profile must
not turn a writable property access into an ambient observation. -/
public def main (args : List String) : IO Unit := do
  let [file, out] := args | throw (IO.userError "expected source and output directory")
  let text ← IO.FS.readFile file
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let nodes ← IO.ofExcept (ESTreeUnits.checkedNodes parsed.program text)
  let decoded ← IO.ofExcept (LinkedInput.decodeOperationsSourceNodes nodes "entry.mjs" []
    (profile := .standaloneECMAScript))
  let state ← IO.ofExcept (initialDecoded [] decoded)
  let move (id : Nat) : MoveOperation := { source := "entry.mjs", target := "worker.mjs", units := [id] }
  let moved ← IO.ofExcept (applyChecked state (move 0))
  let .ordered _ := moved.proof | throw (IO.userError "lost ordered schedule evidence")
  unless (moved.program.find "worker.mjs").map (fun m => m.body.map Prod.fst) == some [0] do
    throw (IO.userError "the saved constructor did not move")
  let mut files : ESTree.Files := ∅
  for name in ["entry.mjs", "worker.mjs"] do
    let source ← IO.FS.readFile (System.FilePath.mk out / name)
    let read ← IO.ofExcept (NativeJs.resolveSource source)
    files := files.insert name read.program
  let check profile := ConstructedOutput.checkConstructedOutput files moved.program profile
    (some (.single "entry.mjs" nodes)) ["entry.mjs"]
  discard <| IO.ofExcept (check .standaloneECMAScript)
  let .error "reread output differs from the constructed CoreJS program" := check .openWorldReferences
    | throw (IO.userError "expected a CoreJS identity mismatch with open-world readback")
  for program in [state.baseline, moved.program] do
    let link ← IO.ofExcept (checkLink program)
    let run := ReferenceRun.of link []
    discard <| IO.ofExcept run.certificate
  let .error refusal := applyCheckedNaming state (move 4)
    | throw (IO.userError "accepted a fresh lookup ahead of the callback")
  let some failure := refusal.scheduleFailure | throw (IO.userError refusal.reason)
  unless failure.movedUnits.map (·.id) == [4] && failure.crossedUnits.any (·.id == 3) do
    throw (IO.userError s!"expected the read to cross the callback: {repr failure}")
