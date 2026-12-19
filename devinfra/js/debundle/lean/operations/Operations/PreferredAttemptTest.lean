module

import Operations.SelectorResolution
public import Operations.PreferredChoice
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

deriving instance DecidableEq for Move
deriving instance DecidableEq for Step

/-- Read the batch out of the selection the production selector actually
returned. The independent inspection supplies the request-order fixture and
its receipt; it also checks the installed request lists. -/
private def inspectSelected (current : GraphState) (run : Selection current [] false)
    (expected : List String) : IO Unit := do
  match batch : operations false run.steps.toList with
  | [.batch moves rows order] =>
    match seen : current.inspectBatch [] moves rows order false with
    | .error why => throw (IO.userError why.reason)
    | .ok attempt =>
      unless requests attempt.candidate entry == some expected &&
          requests attempt.candidate side == some [dep] do throw (IO.userError "inspected different requests")
      match full : attempt.resume.get with
      | .ok .allOutcomes =>
        have _ := PreferredChoice.selected_plain batch seen full
        pure ()
      | _ => throw (IO.userError "expected an all-outcomes plain receipt")
  | _ => throw (IO.userError "selected log is not one batch")

public def main : IO Unit := do
  let input ← IO.ofExcept <| [(entry, "import './side.mjs'; const a=missingA; const b=missingB; export {a,b};"),
      (side, "import './dep.mjs';"), (dep, "export const tag=0;")].foldlM (init := ({} : GraphInput))
      fun input (file, text) => do
        let parsed ← NativeJs.resolveSource text
        input.push (← GraphModule.fromAST file parsed.program)
  let current ← IO.ofExcept (GraphState.init [] entry input)
  let pin := fun (name : String) => ({ path := name, spec := { imports := some #[], members := #[{ name := some name, binding := { name } }] } } : SelectorCandidates.ModuleSpec)
  let resolve := fun (file chunk : String) (owners : Array SelectorCandidates.ModuleSpec) chunkImports => do
    let some (src, _, _) := input.files.find? (·.1.name == file) | throw (IO.userError file)
    let origin ← IO.ofExcept <| SelectorResolution.certifyWithOrigins input file {
      chunk, program := src.ast, modules := owners, importOrder := owners.map (·.path), chunkImports
      sourceSha256 := some (Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 src.source.toUTF8)) }
    return origin.checked.chunk
  let importer ← resolve side "side" #[] (some #[.chunk "dep"])
  -- The owner order stays reversed. Only the explicitly authored entry row
  -- determines whether the competing host reads retain their startup order.
  for reversed in [false, true] do
    let row : Array AuthoredSpec.DeclaredImport :=
      if reversed then #[.chunk "side", .module "b", .module "a"]
      else #[.chunk "side", .module "a", .module "b"]
    let main ← resolve entry "main" #[pin "b", pin "a"] (some row)
    let steps ← IO.ofExcept (Resolved.steps input [main, importer] [⟨"side",side⟩, ⟨"dep",dep⟩] [])
    unless (steps.flatMap (·.moves)).all (fun m => m.authored && m.operation.importOrder.order.isEmpty) do
      throw (IO.userError "missing explicit empty owner row")
    match execute current [] false steps with
    | .error rejected =>
      unless reversed && rejected.refusal.scheduleFailure.isSome do throw (IO.userError rejected.refusal.reason)
    | .ok (run, _) =>
      if reversed then throw (IO.userError "accepted reversed explicit row")
      unless run.steps.toList = steps && run.state.startupUnits == current.startupUnits do
        throw (IO.userError "changed the authored steps or startup order")
      inspectSelected current run [side,a,b]
