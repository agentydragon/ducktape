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
its receipt; identifying the outer choice does not force either resume. -/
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
  let pin := fun (name : String) => ({ path := name, spec := { members := #[{ name := some name, binding := { name } }] } } : SelectorCandidates.ModuleSpec)
  let resolve := fun (file chunk : String) (owners : Array SelectorCandidates.ModuleSpec) chunkImports => do
    let some (src, _, _) := input.files.find? (·.1.name == file) | throw (IO.userError file)
    let origin ← IO.ofExcept <| SelectorResolution.certifyWithOrigins input file {
      chunk, program := src.ast, modules := owners, importOrder := owners.map (·.path), chunkImports
      sourceSha256 := some (Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 src.source.toUTF8)) }
    return origin.checked.chunk
  let importer ← resolve side "side" #[] (some #[.chunk "dep"])
  -- Mixed explicit/inferred lists can reorder the entry only if it was
  -- inferred. With every list inferred, an already ordered ordinary run
  -- also has a fresh source-order proposal.
  for (explicit, ordered) in [(true,false), (false,false), (false,true)] do
    let row : Option (Array AuthoredSpec.DeclaredImport) :=
      if explicit then some #[.chunk "side", .module "b", .module "a"] else none
    let owners := if ordered then #[pin "a", pin "b"] else #[pin "b", pin "a"]
    let main ← resolve entry "main" owners row
    let chunks := if ordered then [main] else [main, importer]
    let steps ← IO.ofExcept (Resolved.steps input chunks [⟨"side",side⟩, ⟨"dep",dep⟩] [])
    let expected := if ordered then [side,a,b] else [side,b,a]
    unless (steps.flatMap (·.imports)).reverse.lookup entry == some expected do
      throw (IO.userError "unexpected ordinary request list")
    let offer := sourceOrder? current [] chunks steps
    match executePreferred current [] false chunks steps with
    | .error rejected =>
      unless explicit && offer.isNone do throw (IO.userError rejected.refusal.reason)
      let .error ordinary := execute current [] false steps | throw (IO.userError "ordinary succeeded")
      unless rejected.operation == ordinary.operation && rejected.refusal.reason == ordinary.refusal.reason &&
          rejected.refusal.scheduleFailure.isSome do throw (IO.userError "preferred selector lost first refusal")
    | .ok (run, _) =>
      if explicit then throw (IO.userError "accepted reversed explicit row")
      let some (proposal, _) := offer | throw (IO.userError "no source-order proposal")
      if steps = [proposal] then throw (IO.userError "indistinguishable source steps")
      unless run.state.startupUnits == current.startupUnits do throw (IO.userError "lost startup order")
      if ordered then
        unless run.steps.toList = steps do throw (IO.userError "ordered original lost priority")
        let (alternate, _) ← IO.ofExcept ((execute current [] false [proposal]).mapError (·.refusal.reason))
        unless alternate.state.startupUnits == current.startupUnits do throw (IO.userError "expected two ordered choices")
      else
        unless run.steps.toList = [proposal] do throw (IO.userError "wrong fallback request")
        let .error ordinary := execute current [] false steps | throw (IO.userError "expected original refusal")
        unless ordinary.refusal.scheduleFailure.isSome do throw (IO.userError ordinary.refusal.reason)
      inspectSelected current run [side,a,b]
