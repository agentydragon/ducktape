module

import EsmSplit.CoreJS.LinkedInput
import EsmSplit.ESTreeUnits
import NativeJs.Input
import Operations.Move
import Operations.Reference

open CoreJS CoreJS.LinkedBehavior EsmSplit EsmSplit.Approaches.Operations

/-- Use the standalone lowering on the authenticated fixture, then ask Operations
to check the resulting linked programs. The CLI retains its open-world profile. -/
public def main (args : List String) : IO Unit := do
  let [file] := args | throw (IO.userError "expected the writable global fixture")
  let text ← IO.FS.readFile file
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let nodes ← IO.ofExcept (ESTreeUnits.checkedNodes parsed.program text)
  let decoded ← IO.ofExcept (LinkedInput.decodeSingletonSourceNodes nodes "entry.mjs"
    (profile := .standaloneECMAScript))
  let state ← IO.ofExcept (initialDecoded [] decoded)
  let move (id : Nat) : MoveOperation := { source := "entry.mjs", target := "worker.mjs", units := [id] }
  let moved ← IO.ofExcept (applyChecked state (move 0))
  let .ordered _ := moved.proof | throw (IO.userError "lost ordered schedule evidence")
  unless (moved.program.find "worker.mjs").map (fun m => m.body.map Prod.fst) == some [0] do
    throw (IO.userError "the saved constructor did not move")
  for program in [state.baseline, moved.program] do
    let link ← IO.ofExcept (checkLink program)
    let run := ReferenceRun.of link []
    discard <| IO.ofExcept run.certificate
  let .error refusal := applyCheckedNaming state (move 4)
    | throw (IO.userError "accepted a fresh lookup ahead of the callback")
  let some failure := refusal.scheduleFailure | throw (IO.userError refusal.reason)
  unless failure.movedUnits.map (·.id) == [4] && failure.crossedUnits.any (·.id == 3) do
    throw (IO.userError s!"expected the read to cross the callback: {repr failure}")
