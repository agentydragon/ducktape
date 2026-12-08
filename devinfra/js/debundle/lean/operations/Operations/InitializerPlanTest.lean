import Operations.InitializerPlan
import EsmSplit.ESTree.OutputCheck

open EsmSplit.Approaches.Operations

private def makeInput (source : String) : Except String (GraphInput × List Resolved.ChunkPlacement) := do
  let parsed ← ESTree.OutputCheck.parseOriginal source
  let program := parsed.program
  let file ← GraphModule.fromAST "assets/editor-123.js" program
  let input ← ({} : GraphInput).push file
  let placement ← SelectorOutput.resolveChunk {
    chunk := "editor"
    program
    sourceSha256 := some "fixture"
    importOrder := #["components/icons"]
    modules := #[{ path := "components/icons", spec := {
      sourceMatches := #[{
        matchSource := "var owned = 0;"
        kind := .bindings ⟨.local "owned", #[]⟩
      }]
    } }]
  }
  return (input, [{ chunk := "editor", file := file.name, placement }])

private def expectFailure (result : Except String InitializerPlan.Request) (reason : String) : Except String Unit := do
  match result with
  | .ok _ => throw s!"initializer plan unexpectedly resolved: {reason}"
  | .error actual =>
    unless actual.contains reason do throw s!"expected refusal mentioning {reason}, got {actual}"

private def exercise : Except String Unit := do
  let plan ← InitializerPlan.parse
    "chunk: editor\nowner: Components/Icons\nhelper: initializeIcon\nmatch: |\n  var selected = AST_CONTAINS_STRING(\"unique geometry\");\nbinding: selected\n"
  let preamble := "import { make } from './factory.mjs'; var owned = 0;"
  let (input, placements) ← makeInput <|
    preamble ++ "var unrelated = 1, icon = make('unique geometry'), later = 2;"
  let request ← InitializerPlan.resolve plan input placements
  unless request == {
      source := "assets/editor-123.js"
      target := "assets/editor/components/icons.mjs"
      ordinal := FileUnitOrdinal.ofNat 3
      helper := "initializeIcon"
      binding := "icon"
    } do
    throw s!"unexpected initializer request: {repr request}"

  let (ambiguous, ambiguousPlacements) ← makeInput <|
    preamble ++ "var first = make('unique geometry'); var second = make('unique geometry');"
  expectFailure (InitializerPlan.resolve plan ambiguous ambiguousPlacements) "ambiguous"
  expectFailure (InitializerPlan.resolve { plan with owner := "missing" } input placements) "unknown owner"
  let (missing, missingPlacements) ← makeInput (preamble ++ "var icon = make('another shape');")
  expectFailure (InitializerPlan.resolve plan missing missingPlacements) "noMatch"

  let [ordinary] := placements | throw "expected one ordinary placement"
  let ownership := ordinary.placement.ownership
  let claimed := { ordinary with placement := { ordinary.placement with ownership := {
    ownership with units := ownership.units.modify 3 fun unit => { unit with owner := some plan.owner }
  } } }
  expectFailure (InitializerPlan.resolve plan input [claimed]) "must be retained"

def main : IO Unit := IO.ofExcept exercise
