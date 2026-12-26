module

import Checker.Graph.Transition
import Checker.Ownership.PlacementIntent
import CoreJS.Modules.ConstructedOutput
import NativeJS.Input

open Debundle.Request

namespace Debundle.Checker

open CoreJS PlacementIntent

private def add (input : GraphInput) (name text : String) : Except String GraphInput := do
  let parsed ← NativeJS.resolveSource text
  input.push (← GraphModule.fromAST name parsed.program)

private def move (graph : GraphState) (request : MoveOperation) : IO GraphState :=
  IO.ofExcept ((graph.apply (.move request) []).mapError (·.reason))

private def entry := "entry.mjs"
private def valuesFile := "values.mjs"

/-- With an import before the library, its local ordinals are not graph
IDs. The second selected declaration still has ordinal 2 in the target module. -/
private def interleaved : IO Unit := do
  let lib := "lib.mjs"
  let input ← IO.ofExcept (add {} entry "import { result } from './lib.mjs'; export { result };")
  let input ← IO.ofExcept (add input lib
    "const a = 7; const b = 7; const c = 7; export const result = a + b + c;")
  let graph ← IO.ofExcept (GraphState.init [] entry input)
  let first : MoveOperation := ⟨lib, valuesFile, [0, 2], .exact []⟩
  let second : MoveOperation := ⟨valuesFile, "last.mjs", [2], .exact []⟩
  let mid ← move graph first
  let final ← move mid second
  let verify := check graph.before [2, 4]
  let _ ← IO.ofExcept (verify [first] mid.checked.program)
  let _ ← IO.ofExcept (verify [first, second] final.checked.program)
  for bad in [{ second with units := [1] }, { second with source := lib }] do
    if (replay graph.before [2, 4] [first, bad]).isOk then
      throw (IO.userError "accepted a renumbered statement or stale source module")

/-- Both layouts have the same ordered schedule and public cells. Replace
both the constructor's expectation and the files, keeping intent fixed. -/
private def wrongOwner : IO Unit := do
  let input ← IO.ofExcept (add {} entry "const a = 7; const b = 7; export const result = a + b;")
  match initResult : GraphState.init [] entry input with
  | .error why => throw (IO.userError why)
  | .ok graph =>
    let intended : MoveOperation := ⟨entry, valuesFile, [0], .exact []⟩
    let other := { intended with units := [0, 1] }
    let requested ← move graph intended
    let ops := [Operation.move other, .move intended]
    match run : applyKeepGoing (·.apply · []) graph ops with
    | (substituted, refused) =>
      unless refused.map (·.operation) == [2] do
        throw (IO.userError "expected only the repeated target to be refused")
      let verify := check graph.before [3]
      let _ ← IO.ofExcept (verify [intended] requested.checked.program)
      let files : ESTree.Files := .ofList [
        (entry, (← IO.ofExcept (NativeJS.resolveSource
          "import { a, b } from './values.mjs'; export const result = a + b;")).program),
        (valuesFile, (← IO.ofExcept (NativeJS.resolveSource
          "const a = 7; const b = 7; export { a, b };")).program)]
      let expected := substituted.checked.program
      let ⟨read⟩ ← IO.ofExcept (ConstructedOutput.checkConstructedOutput files expected)
      have _verified := (GraphState.applyKeepGoing_placement (existing := []) initResult run).readback read
      let actual ← IO.ofExcept (ConstructedOutput.decodeConstructedOutput files expected)
      let _ ← IO.ofExcept (verify [other] actual)
      if (verify [intended] actual).isOk then
        throw (IO.userError "the substituted layout overrode the accepted move")
      -- Same IDs, owners, public result and literal values, different bindings.
      let swapped := files.insert valuesFile (← IO.ofExcept (NativeJS.resolveSource
        "const b = 7; const a = 7; export { a, b };")).program
      let changed ← IO.ofExcept (ConstructedOutput.decodeConstructedOutput swapped expected)
      let assignment ← IO.ofExcept (replay graph.before [3] [other])
      let _ ← IO.ofExcept (checkPlaces assignment graph.before changed)
      if (verify [other] changed).isOk then
        throw (IO.userError "equal values disguised a change of binding at an ordinal")

end Debundle.Checker

public def main : IO Unit := do
  Debundle.Checker.interleaved
  Debundle.Checker.wrongOwner
