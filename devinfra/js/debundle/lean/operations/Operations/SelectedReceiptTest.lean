module

import Operations.ScalarAuthored
import Operations.ScalarJoined
import Operations.SelectedReceipt

open CoreJS EsmSplit EsmSplit.Approaches.Operations ModuleFiles ScalarAuthored

private structure Bound {f : Frozen} (h : Handoff f) (s : GraphState) (a : BatchAttempt s)
    (tree : Readback) where
  initialized : GraphState.init [.ecmascript] ScalarTree.entry h.input = .ok s
  physical : PreparedReadback.Evidence h.input s a.parts a.program tree
  run : ScalarJoined.Verified h.input s (PreparedReadback.view s a.parts) 128 tree
  same : run.program = a.candidate
  selected : ∃ moves rows order next,
    Resolved.Step.batch h.steps = .batch moves rows order ∧
    s.FromBatchPlan [] moves rows order false a.parts ∧
    BatchSelection.Picked s [] moves rows order (.ok (false, next)) ∧
    s.apply (Resolved.Step.batch h.steps) [] = .ok next ∧
    next.parts = a.parts ∧ next.layout.strength = .allOutcomes ∧
    next.layout.installed = run.program

private def stage {f : Frozen} (h : Handoff f) (out : System.FilePath) : IO Unit := do
  match init : GraphState.init [.ecmascript] ScalarTree.entry h.input with
  | .error why => throw (IO.userError why)
  | .ok s =>
    match op : Resolved.Step.batch h.steps with
    | .batch moves rows order =>
      match seen : s.inspectBatch [] moves rows order false with
      | .error why => throw (IO.userError why.reason)
      | .ok a =>
        match full : a.resume.get with
        | .error why => throw (IO.userError why.reason)
        | .ok .allOutcomes =>
          let v := PreparedReadback.view s a.parts
          let parts ← IO.ofExcept (ScalarTree.outputParts h.input v)
          let _ ← IO.ofExcept (← certifyOutput parts (out / "emitted") (out / "work") fun tree => pure do
            let ⟨physical⟩ ← PreparedReadback.check h.input s a.parts a.program tree
            let installed := physical.installed (GraphState.inspectBatch_checked seen).1
            let ⟨schedule⟩ ← ScalarSchedule.check a.pair
            let src ← ScalarStartup.source s.installed v.startupDisplay 128
            let run : ScalarJoined.Verified h.input s v 128 tree :=
              ScalarJoined.Verified.ofSchedule installed schedule src
            have proof := BatchSelection.selectedReceipt seen full physical run
            let receipt : Bound h s a tree := ⟨init, physical, run, proof.2.1, by
              obtain ⟨plan, _, next, picked, applied, parts, strength, same⟩ := proof
              exact ⟨moves, rows, order, next, op, plan, picked, by rw [op]; exact applied,
                parts, strength, same⟩⟩
            return (⟨tree, receipt⟩ : (t : Readback) × Bound h s a t))
          pure ()
        | .ok _ => throw (IO.userError "plain attempt did not establish all outcomes")
    | _ => throw (IO.userError "expected one resolved batch")

public def main (args : List String) : IO Unit := do
  let [dir, out] := args | throw (IO.userError "expected fixture and output directories")
  let f ← ScalarAuthored.load (System.FilePath.mk dir)
  let h ← IO.ofExcept (ScalarAuthored.resolve f)
  stage h (System.FilePath.mk out)
