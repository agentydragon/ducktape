module

import Operations.Callable.Source
import EsmSplit.ESTree.Map

open EsmSplit EsmSplit.Approaches.Operations ModuleFiles
open EsmSplit.Approaches.Operations.CallableSource

private def left := "function () { /* 🌱 left */ return seed; }"
private def right := "function () { /* 🌵 next */ return seed; }"

private def outer (a b : String) :=
  "function make() {\n  return [" ++ a ++ ", " ++ b ++ "];\n}"

private def entry := "entry.mjs"
private def library := "library.mjs"
private def target := "sub/factory.mjs"

private structure Split where
  input : GraphInput
  initial : GraphState
  final : GraphState

private def split (body : String) (rename := false) : Except String Split := do
  let add (input : GraphInput) (name source : String) := do
    let parsed ← NativeJs.resolveSource source
    input.push (← GraphModule.fromAST name parsed.program (some parsed.writtenImports.toList))
  let input ← add {} entry "import { result } from './library.mjs'; export const answer = result;"
  let input ← add input library ("const seed = '🌱';\n" ++ body ++ "\nexport const result = make();")
  let initial ← GraphState.init [] entry input
  let moved ← (initial.apply (.move ⟨library, target, [0, 1], .exact []⟩) []).mapError (·.reason)
  let final ← if rename then (moved.apply (.rename ⟨target, "make", "build"⟩) []).mapError (·.reason)
    else pure moved
  return ⟨input, initial, final⟩

private def stage (root : System.FilePath) (name : String) (author expected : Split)
    (wanted : List (Option String)) : IO Unit := do
  let parts ← author.final.checked.parts.mapM fun part => do
    let programs ← IO.ofExcept (ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
      author.final.nodes part.file.source (some part.file.name) part.renames.display)
    pure ({ programs, source := part.file.source, sourceNodes := part.file.nodes,
            renames := part.renames } : OutputPart)
  let verdict ← certifyOutput parts (root / name) (root / "work") fun tree => do
    let _ ← IO.ofExcept <| (GraphRealization.check author.input author.initial author.final tree).mapError
      fun why => s!"{name} author: {why}"
    let ⟨valid⟩ ← IO.ofExcept <| (GraphRealization.check expected.input expected.initial expected.final tree).mapError
      fun why => s!"{name} expected: {why}"
    let staged ← NativeJs.readSource (tree.directory / target)
    let some file := tree.files.get? target | throw (IO.userError "missing generated module")
    unless file.sourceText == some staged do throw (IO.userError "missing physical text")
    -- Entry consumes IDs 0 and 1; library unit 1 is graph unit 3.
    let some (src, dst) := locations? expected.input expected.initial expected.final tree 3
      | throw (IO.userError s!"{name}: cannot recover the relocated function")
    unless dst.text == staged do throw (IO.userError "wrong physical owner")
    if name == "moved" then
      unless src.text.contains (outer left right) && src.text != staged do
        throw (IO.userError "lost original module text")
      let missing := { tree with files := tree.files.erase target }
      let stripped := { tree with files := tree.files.insert target { file with sourceText := none } }
      for bad in [missing, stripped] do
        if (locations? expected.input expected.initial expected.final bad 3).isSome then
          throw (IO.userError "missing staged source acquired evidence")
    -- The swapped bodies have equal width and identical normalized syntax.
    -- Supplying the other graph's original text must not authenticate them.
    if name == "swapped" && (locations? author.input expected.initial expected.final tree 3).isSome then
      throw (IO.userError "accepted text from a different input graph")
    for (want, index) in wanted.zipIdx do
      let part := index + 1
      let found := check? valid 3 part
      unless found.map (·.text) == want do
        throw (IO.userError s!"{name}: wrong text for part {part}: {found.map (·.text)}")
    for (unit, part) in [(3, 0), (3, wanted.length + 1), (2, 1), (20, 1)] do
      if (check? valid unit part).isSome then throw (IO.userError "nonexistent callable acquired text")
    pure (.ok ())
  IO.ofExcept verdict

private def malformed : IO Unit := do
  let text := outer left right
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let #[unit] := parsed.program.body | throw (IO.userError "expected one source unit")
  for span in [none, some (⟨0, 1⟩ : ESTree.Span)] do
    let bad := Id.run <| ESTree.Map.moduleItem { function := fun f => pure { f with span }, taggedQuasi := pure } unit.item
    if let some got := ranges? 3 bad then
      throw (IO.userError s!"accepted missing or duplicate ranges {repr span}: {repr got}")
  let method ← IO.ofExcept (NativeJs.resolveSource "const o = { method() { return 1; } };")
  let #[obj] := method.program.body | throw (IO.userError "expected one object unit")
  unless raw? ⟨method.program.sourceText.getD "", obj⟩ 3 1 == some "method() { return 1; }" do
    throw (IO.userError "licensed a method's synthetic function node")
  let arrow ← IO.ofExcept (NativeJs.resolveSource "const f = () => 7;")
  let #[expr] := arrow.program.body | throw (IO.userError "expected one arrow unit")
  if (ranges? 3 expr.item).isSome then throw (IO.userError "accepted a nonordinary site")
  for span in [⟨1, 2⟩, ⟨2, 3⟩, ⟨3, 3⟩, ⟨3, 1⟩, ⟨0, 5⟩] do
    if (slice? "a🌱b" span).isSome then throw (IO.userError s!"accepted invalid span {repr span}")

public def main : IO Unit := IO.FS.withTempDir fun root => do
  malformed
  let original ← IO.ofExcept (split (outer left right))
  stage root "moved" original original [some (outer left right), some left, some right]
  let nested := "function () { return " ++ left ++ "; }"
  let deeper ← IO.ofExcept (split (outer nested right))
  stage root "deeper" deeper deeper [some (outer nested right), some nested, some left, some right]
  let comment ← IO.ofExcept (split (outer (left.replace "left" "other") right))
  stage root "comment" comment original [none, none, some right]
  let space ← IO.ofExcept (split (outer left (right.replace "return " "return  ")))
  stage root "space" space original [none, some left, none]
  let swapped ← IO.ofExcept (split (outer right left))
  stage root "swapped" swapped original [none, none, none]
  let renamed ← IO.ofExcept (split (outer left right) true)
  stage root "rename" renamed renamed [none, some left, some right]
  let request ← IO.ofExcept (split "function make() { return import('./dep.mjs'); }")
  stage root "request" request request [none]
