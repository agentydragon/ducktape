module

import Operations.Graph
import Operations.PlacementIntent
import EsmSplit.CoreJS.Modules.ConstructedOutput
import NativeJs.Input

namespace EsmSplit.Approaches.Operations

open CoreJS PlacementIntent

private def add (input : GraphInput) (name text : String) : Except String GraphInput := do
  let parsed ← NativeJs.resolveSource text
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
    let step := leveled (fun s : GraphState => s.layout.strength) (·.apply · [])
    match run : applyKeepGoing step (graph, #[]) ops with
    | ((substituted, levels), refused) =>
      unless refused.map (·.operation) == [2] do
        throw (IO.userError "expected only the repeated target to be refused")
      for state in [requested, substituted] do
        unless state.layout.proof matches .ordered _ do
          throw (IO.userError "control changed evaluation order")
      let verify := check graph.before [3]
      let _ ← IO.ofExcept (verify [intended] requested.checked.program)
      let files : ESTree.Files := .ofList [
        (entry, (← IO.ofExcept (NativeJs.resolveSource
          "import { a, b } from './values.mjs'; export const result = a + b;")).program),
        (valuesFile, (← IO.ofExcept (NativeJs.resolveSource
          "const a = 7; const b = 7; export { a, b };")).program)]
      let expected := substituted.checked.program
      let ⟨read⟩ ← IO.ofExcept (ConstructedOutput.checkConstructedOutput files expected)
      have _verified := (GraphState.applyKeepGoing_placement (existing := []) initResult run).readback read
      let actual ← IO.ofExcept (ConstructedOutput.decodeConstructedOutput files expected)
      let _ ← IO.ofExcept (verify [other] actual)
      if (verify [intended] actual).isOk then
        throw (IO.userError "the substituted layout overrode the accepted move")
      -- Same IDs, owners, public result and literal values, different bindings.
      let swapped := files.insert valuesFile (← IO.ofExcept (NativeJs.resolveSource
        "const b = 7; const a = 7; export { a, b };")).program
      let changed ← IO.ofExcept (ConstructedOutput.decodeConstructedOutput swapped expected)
      let assignment ← IO.ofExcept (replay graph.before [3] [other])
      let _ ← IO.ofExcept (checkPlaces assignment graph.before changed)
      if (verify [other] changed).isOk then
        throw (IO.userError "equal values disguised a change of binding at an ordinal")

/-- Parse the generated file independently: the parser reports a name and the
lowerer retains the frozen target. Neither fact by itself identifies a site. -/
private def literalImportReport : IO Unit := do
  let owner := "writer.mjs"
  let writer ← IO.ofExcept (NativeJs.resolveSource
    "import { initial } from './entry.mjs'; export function write() { initial = 3; }")
  let provider ← IO.ofExcept (NativeJs.resolveSource "export const initial = 1;")
  let files : ESTree.Files := .ofList [(owner, writer.program), (entry, provider.program)]
  -- Only names and ordinals are inputs to this decoder. The placeholder
  -- statement cannot supply the assignment that the witness must recover.
  let shape : Program := ⟨entry, [⟨entry, [], [(0, .expr (.num 0))], []⟩, ⟨owner, [], [(1, .expr (.num 0))], []⟩]⟩
  let raw ← IO.ofExcept (ConstructedOutput.decodeConstructedOutput files shape)
  let reports : Std.TreeMap String (List String) :=
    .ofList [(entry, provider.writtenImports.toList), (owner, writer.writtenImports.toList)]
  let check := ConstructedOutput.checkLiteralImportWrite
  let _ ← IO.ofExcept (check reports raw owner 1 "initial")
  if (check reports raw owner 0 "initial").isOk || (check reports raw entry 1 "initial").isOk ||
      (check reports raw owner 1 "other").isOk || (check (reports.insert entry ["extra"]) raw owner 1 "initial").isOk ||
      (check (reports.erase owner) raw owner 1 "initial").isOk then
    throw (IO.userError "wrong or unaccounted import write")
  if (check (reports.insert owner ["other"]) raw owner 1 "other").isOk then
    throw (IO.userError "a matching report hid a different parsed target")
  for fn in ["write() { initial = 3; initial = 4; }", "write(rhs) { initial = rhs(); }"] do
    let parsed ← IO.ofExcept (NativeJs.resolveSource
      ("import { initial } from './entry.mjs'; export function " ++ fn))
    unless parsed.writtenImports.toList == ["initial"] do
      throw (IO.userError "expected the same parser report for the changed body")
    let changed ← IO.ofExcept (ConstructedOutput.decodeConstructedOutput (files.insert owner parsed.program) shape)
    if (check reports changed owner 1 "initial").isOk then
      throw (IO.userError "a name report hid an unsupported function body")
  if (ConstructedOutput.checkNoWrittenImports reports).isOk then
    throw (IO.userError "site identification unexpectedly authorized publishing")

end EsmSplit.Approaches.Operations

public def main : IO Unit := do
  EsmSplit.Approaches.Operations.interleaved
  EsmSplit.Approaches.Operations.wrongOwner
  EsmSplit.Approaches.Operations.literalImportReport
