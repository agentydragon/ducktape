module

import Operations.BatchSelection
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def check (blocked : Bool) : IO Unit := do
  let entry := "entry.mjs"
  let source := if blocked then
    "const table = new WeakMap([]); const key = new WeakMap([]); const barrier = new WeakMap([]); const alias = (new WeakMap([]), table); export const pair = [key, alias, barrier];"
    else "const table = new WeakMap([]); const key = { id: 7 }; const alias = table; export const pair = [key, alias];"
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let start ← IO.ofExcept (GraphState.init [.ecmascript] entry input)
  let table ← IO.ofExcept ((start.apply (.move ⟨entry, "table.mjs", [0], .exact []⟩) []).mapError (·.reason))
  let s ← IO.ofExcept ((table.apply (.move ⟨entry, "key.mjs", [1], .exact []⟩) []).mapError (·.reason))
  let moves : List MoveOperation := [⟨entry, "alias.mjs", [if blocked then 3 else 2], .exact ["table.mjs"]⟩]
  let p ← IO.ofExcept ((s.inspectBatch [] moves [] .checked false).mapError (·.reason))
  let k ← IO.ofExcept ((s.inspectBatch [] moves [] .checked true).mapError (·.reason))
  unless BatchSelection.retryGate .checked p k do throw (IO.userError "expected a changed evaluation order")
  -- No call to apply for the batch: inspected_decision identifies its actual result.
  match blocked, p.resume.get, k.resume.get, BatchSelection.decision .checked p k with
  | false, .ok .upToStop, .ok .allOutcomes, .ok (true, .allOutcomes) =>
    let requests := fun (a : BatchAttempt s) => (a.program.find entry).map fun m => (m.imports.map (·.source)).eraseDups
    unless requests p == some ["key.mjs", "alias.mjs"] &&
        requests k == some ["table.mjs", "key.mjs", "alias.mjs"] do
      throw (IO.userError "selected the wrong entry requests")
  | true, .error plain, .error kept, .error both =>
    let ids := fun (r : Refusal) => r.scheduleFailure.map fun failure => failure.namedUnits.map (·.id)
    unless ids plain == some [0, 1] && ids kept == some [2, 3] &&
        both.reason == plain.reason && (both.retainedFailure.map (·.reason)) == some kept.reason do
      throw (IO.userError "lost a motion refusal")
  | _, _, _, _ => throw (IO.userError s!"unexpected selection (blocked={blocked})")

public def main : IO Unit := do
  check false
  check true
