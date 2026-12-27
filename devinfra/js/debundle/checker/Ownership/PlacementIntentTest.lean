module

import Checker.Graph.Layout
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

private def move (graph : LinkedGraph) (request : MoveOperation) : IO GraphState :=
  IO.ofExcept ((LinkedGraph.applyLayout graph
    { moves := [request], imports := [{ module := request.source, requests := [request.target] }] } []).mapError (·.reason))

private def entry := "entry.mjs"
private def valuesFile := "values.mjs"

/-- With an import before the library, its local ordinals are not graph
IDs. The second selected declaration still has ordinal 2 in the target module. -/
private def interleaved : IO Unit := do
  let lib := "lib.mjs"
  let input ← IO.ofExcept (add {} entry "import { result } from './lib.mjs'; export { result };")
  let input ← IO.ofExcept (add input lib
    "const a = 7; const b = 7; const c = 7; export const result = a + b + c;")
  let graph ← IO.ofExcept (LinkedGraph.init [] entry input)
  let first : MoveOperation := ⟨lib, valuesFile, [0], []⟩
  let second : MoveOperation := ⟨lib, "last.mjs", [2], []⟩
  let final ← IO.ofExcept ((LinkedGraph.applyLayout graph
    { moves := [first, second], imports := [
      { module := entry, requests := [lib] }, { module := lib, requests := [valuesFile, "last.mjs"] }] } []).mapError (·.reason))
  let verify := check graph.before [2, 4]
  let _ ← IO.ofExcept (verify [first, second] final.checked.program)
  for bad in [{ second with units := [0] }, { second with source := valuesFile }] do
    if (replay graph.before [2, 4] [first, bad]).isOk then
      throw (IO.userError "accepted a renumbered statement or stale source module")

/-- Both layouts have the same ordered schedule and public cells. Replace
both the constructor's expectation and the files, keeping intent fixed. -/
private def wrongOwner : IO Unit := do
  let input ← IO.ofExcept (add {} entry "const a = 7; const b = 7; export const result = a + b;")
  match initResult : LinkedGraph.init [] entry input with
  | .error why => throw (IO.userError why)
  | .ok graph =>
    let intended : MoveOperation := ⟨entry, valuesFile, [0], []⟩
    let other := { intended with units := [0, 1] }
    let .error _ := LinkedGraph.applyLayout graph
        { moves := [other, intended], imports := [{ module := entry, requests := [valuesFile] }] } [] |
      throw (IO.userError "accepted two moves to the same target")
    let requested ← move graph intended
    match accepted : LinkedGraph.applyLayout graph
        { moves := [other], imports := [{ module := entry, requests := [valuesFile] }] } [] with
    | .error why => throw (IO.userError why.reason)
    | .ok substituted =>
      let verify := check graph.before [3]
      let _ ← IO.ofExcept (verify [intended] requested.checked.program)
      let files : ESTree.Files := .ofList [
        (entry, (← IO.ofExcept (NativeJS.resolveSource
          "import { a, b } from './values.mjs'; export const result = a + b;")).program),
        (valuesFile, (← IO.ofExcept (NativeJS.resolveSource
          "const a = 7; const b = 7; export { a, b };")).program)]
      let expected := substituted.checked.program
      let ⟨read⟩ ← IO.ofExcept (ConstructedOutput.checkConstructedOutput files expected)
      have _verified := (LinkedGraph.applyLayout_placement (existing := []) initResult accepted).readback read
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
