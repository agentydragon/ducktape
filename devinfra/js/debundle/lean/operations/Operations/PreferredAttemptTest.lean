module

import Operations.SelectorResolution
import EsmSplit.CoreJS.SyntaxMatch
import Hash.Sha256.Fast
import Hash.Sha256.Hex
import NativeJs.Input

open CoreJS EsmSplit.Approaches.Operations Resolved SelectorReadback

private def entry := "entry.mjs"
private def side := "side.mjs"
private def dep := "dep.mjs"
private def a := "main/a.mjs"
private def b := "main/b.mjs"

private def requests (p : Program) (file : String) :=
  (p.find file).map fun m => (m.imports.map (·.source)).eraseDups

/-- Supply false for both inspections. Only executePreferred tells us which
proposal won. Its source-order fallback is a fresh batch. -/
private def inspect (current : GraphState) (steps : List Step) (order : List String) : IO (BatchAttempt current) := do
  let .batch moves imports .checked := Step.batch steps | throw (IO.userError "expected checked batch")
  match current.inspectBatch [] moves imports .checked false with
  | .error why => throw (IO.userError why.reason)
  | .ok attempt =>
    unless requests attempt.candidate entry == some order && requests attempt.candidate side == some [dep] do
      throw (IO.userError "inspected different requests")
    return attempt

public def main : IO Unit := do
  let input ← IO.ofExcept <| [(entry, "import './side.mjs'; const a=missingA; const b=missingB; export {a,b};"),
      (side, "import './dep.mjs';"), (dep, "export const tag=0;")].foldlM (init := ({} : GraphInput))
      fun input (file, text) => do
        let parsed ← NativeJs.resolveSource text
        input.push (← GraphModule.fromAST file parsed.program)
  let current ← IO.ofExcept (GraphState.init [] entry input)
  let pin := fun (name : String) => ({ path := name, spec := { members := #[{ name := some name, binding := { name } }] } } : SelectorCandidates.ModuleSpec)
  let resolve := fun (file chunk : String) (owners : Array SelectorCandidates.ModuleSpec) chunkImports => do
    let some (src, _, _) := input.files.find? (·.1.name == file) | throw (IO.userError file)
    let origin ← IO.ofExcept <| SelectorResolution.certifyWithOrigins input file {
      chunk, program := src.ast, modules := owners, importOrder := owners.map (·.path), chunkImports
      sourceSha256 := some (Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 src.source.toUTF8)) }
    return origin.checked.chunk
  let importer ← resolve side "side" #[] (some #[.chunk "dep"])
  for explicit in [true, false] do
    let row : Option (Array AuthoredSpec.DeclaredImport) := if explicit then some #[.chunk "side", .module "b", .module "a"] else none
    let main ← resolve entry "main" #[pin "b", pin "a"] row
    let chunks := [main, importer]
    let steps ← IO.ofExcept (Resolved.steps input chunks [⟨"side",side⟩, ⟨"dep",dep⟩] [])
    let first ← inspect current steps [side,b,a]
    let .error firstWhy := first.resume.get | throw (IO.userError "unsafe first attempt passed motion")
    let .error ordinary := execute current [] false steps | throw (IO.userError "ordinary selector accepted")
    unless firstWhy.scheduleFailure.isSome && ordinary.refusal.reason == firstWhy.reason do
      throw (IO.userError "first attempt lost its schedule refusal")
    let result := executePreferred current [] false chunks steps
    if explicit then
      unless (sourceOrder? current [] chunks steps).isNone do throw (IO.userError "replaced explicit row")
      let .error rejected := result | throw (IO.userError "accepted explicit reversed row")
      unless rejected.operation == ordinary.operation && rejected.refusal.reason == firstWhy.reason &&
          rejected.refusal.scheduleFailure.isSome do throw (IO.userError "preferred selector lost first refusal")
    else
      let some (proposal, _) := sourceOrder? current [] chunks steps | throw (IO.userError "no fallback")
      let second ← inspect current [proposal] [side,a,b]
      let .ok strength := second.resume.get | throw (IO.userError "fallback failed motion")
      let (selected, _) ← IO.ofExcept (result.mapError (·.refusal.reason))
      unless selected.state.startupUnits == current.startupUnits && strength == selected.state.layout.strength &&
          (SyntaxMatch.programEq second.candidate selected.state.layout.installed).isSome &&
          (SyntaxMatch.programEq first.candidate selected.state.layout.installed).isNone do
        throw (IO.userError "selected installation does not identify the successful fallback")
