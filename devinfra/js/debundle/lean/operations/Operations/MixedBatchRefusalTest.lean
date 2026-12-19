module

import Operations.Graph
import NativeJs.Input

open CoreJS EsmSplit.Approaches.Operations

private def library := "library.mjs"
private def left := "left.mjs"
private def right := "right.mjs"

private def add (input : GraphInput) (name text : String) : Except String GraphInput := do
  let parsed ← NativeJs.resolveSource text
  input.push (← GraphModule.fromAST name parsed.program (some parsed.writtenImports.toList))

/-- The entry sees the same interface in every case. The helper reading hidden
needs a back edge to the original library; it must not add a public cell there.
Reversing the siblings independently changes which unbound read throws first. -/
private def fixture (exportHidden : Bool) : Except String GraphState := do
  let input ← add {} "entry.mjs" "import {result} from './library.mjs'; export {result};"
  let visibility := if exportHidden then "export " else ""
  let input ← add input library ("const a = missingA; const b = missingB; " ++ visibility ++
    "const hidden = 1; export function read() { return hidden; } export const result = a + b;")
  (GraphState.init [] "entry.mjs" input).mapError toString

private def moves : List MoveOperation :=
  [⟨library, left, [0,3], .declared [library]⟩, ⟨library, right, [1], .declared []⟩]

private def checkExportRefusal (why : Refusal) : IO Unit := do
  unless why.scheduleFailure.isNone && why.reason.contains library &&
      why.reason.contains "extra 1" && why.reason.contains "hidden" do
    throw (IO.userError s!"expected the extra library export: {why.reason}")

public def main : IO Unit := do
  for exportHidden in [true, false] do
    let state ← IO.ofExcept (fixture exportHidden)
    for reversed in [false, true] do
      let requests := [(library, if reversed then [right, left] else [left, right])]
      let ordinary := state.apply (.batch moves requests .checked) []
      let inspected := state.inspectBatch [] moves requests .checked false
      -- With both faults, inspection stops at exports before it can return
      -- a resumable attempt. Production still reports motion first.
      match exportHidden, reversed, ordinary, inspected with
      | true, false, .ok next, .ok attempt =>
        let .ok strength := attempt.resume.get | throw (IO.userError "safe resume refused")
        unless strength == next.layout.strength do throw (IO.userError "wrong proof strength")
      | true, true, .error motion, .ok attempt =>
        let .error why := attempt.resume.get | throw (IO.userError "unsafe resume accepted")
        unless motion.scheduleFailure.isSome && why.reason == motion.reason do
          throw (IO.userError s!"expected schedule refusal: {motion.reason}")
      | false, false, .error ordinaryWhy, .error inspectedWhy =>
        checkExportRefusal ordinaryWhy
        checkExportRefusal inspectedWhy
      | false, true, .error motion, .error extra =>
        unless motion.scheduleFailure.isSome do throw (IO.userError motion.reason)
        checkExportRefusal extra
      | _, _, _, _ => throw (IO.userError s!"unexpected verdict: exportHidden={exportHidden}, reversed={reversed}")
