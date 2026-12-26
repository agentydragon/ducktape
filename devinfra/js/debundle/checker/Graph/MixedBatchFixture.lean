module

public import Checker.Graph.Transition
import NativeJS.Input

public section

open Debundle.Request

namespace Debundle.Checker.MixedBatchFixture

open CoreJS

def library := "library.mjs"
def left := "left.mjs"
def right := "right.mjs"

def add (input : GraphInput) (name text : String) : Except String GraphInput := do
  let parsed ← NativeJS.resolveSource text
  input.push (← GraphModule.fromAST name parsed.program (some parsed.writtenImports.toList))

/-- The entry sees the same interface in every case. The helper reading hidden
needs a back edge to the original library; it must not add a public cell there.
Reversing the siblings independently changes which unbound read throws first. -/
def fixture (exportHidden : Bool) : Except String GraphState := do
  let input ← add {} "entry.mjs" "import {result} from './library.mjs'; export {result};"
  let visibility := if exportHidden then "export " else ""
  let input ← add input library ("const a = missingA; const b = missingB; " ++ visibility ++
    "const hidden = 1; export function read() { return hidden; } export const result = a + b;")
  (GraphState.init [] "entry.mjs" input).mapError toString

def moves : List MoveOperation :=
  [⟨library, left, [0,3], .declared [library]⟩, ⟨library, right, [1], .declared []⟩]

def earlyState : Except String GraphState := do
  let entry := "counter-entry.mjs"
  let input ← add {} entry
    "const seed = 7; export let count = seed; export function bump() { return ++count; }"
  GraphState.init [] entry input

def earlyMoves : List MoveOperation :=
  [⟨"counter-entry.mjs", "producer.mjs", [1,2], .declared ["counter-entry.mjs"]⟩]

end Debundle.Checker.MixedBatchFixture

end
