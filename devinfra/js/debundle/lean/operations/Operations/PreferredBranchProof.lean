module

public import Operations.BatchSelection
public import Operations.SelectorReadback
import all Operations.SelectorReadback
import all Operations.Graph

public section
namespace EsmSplit.Approaches.Operations.PreferredBranchProof

open Resolved SelectorReadback

variable {s next : GraphState} {existing : List String} {steps : List Step}
  {ms : List MoveOperation} {rows : List (String × List String)} {order : BatchOrder}

/-- A tagged inner winner determines the entire non-sequential execute result,
including the original resolved steps and the level attached to the batch. -/
theorem execute_picked {flag : Bool} (ne : steps ≠ [])
    (op : Step.batch steps = .batch ms rows order)
    (picked : BatchSelection.Picked s existing ms rows order (.ok (flag,next))) :
    ∃ run : Selection s existing false,
      execute s existing false steps = .ok (run, #[some (next.layout.strength, ms)]) ∧
      run.state = next ∧ run.steps = steps.toArray := by
  have applied : s.apply (.batch ms rows order) existing = .ok next := (BatchSelection.erase picked).symm
  have ops : operations false steps = [.batch ms rows order] := by
    cases steps <;> simp_all [operations]
  unfold execute
  split
  · rename_i e h
    simp [ops, applyAll, leveled, applied, Except.mapError, bind, Except.bind, pure, Except.pure,
      List.zipIdx_cons] at h
  · rename_i st levels h
    have eq : (next, #[some (next.layout.strength,ms)]) = (st,levels) := by
      apply Except.ok.inj (ε := LogRefusal)
      simpa [ops, applyAll, leveled, applied, Operation.moveOps, Except.mapError, bind,
        Except.bind, pure, Except.pure, List.zipIdx_cons] using h
    cases eq
    exact ⟨_,rfl,rfl,rfl⟩

/-- Transport the inspected physical startup order across an actual batch
selection. The entry follows from placement on both sides. -/
theorem plain_execution {ps entry input attempt}
    (initial : GraphState.init ps entry input = .ok s)
    (ne : steps ≠ []) (op : Step.batch steps = .batch ms rows order)
    (seen : s.inspectBatch existing ms rows order false = .ok attempt)
    (full : attempt.resume.get = .ok .allOutcomes) :
    ∃ run : Selection s existing false,
      execute s existing false steps = .ok (run, #[some (.allOutcomes, ms)]) ∧
      BatchSelection.Picked s existing ms rows order (.ok (false,run.state)) ∧
      run.steps = steps.toArray ∧ run.state.parts = attempt.parts ∧
      run.state.startupUnits = attempt.program.loaded.flatMap (fun m => m.body.map Prod.fst) := by
  obtain ⟨next, chose, _, parts, level⟩ := BatchSelection.plain_full seen full
  obtain ⟨run, ok, state, log⟩ := execute_picked ne op chose
  rw [level] at ok
  have left := (GraphState.applyAll_placement initial run.ran).entry
  have right := (GraphState.inspectBatch_checked seen).2.1.entry
  have entryEq := left.trans right.symm
  have shape := (GraphState.inspectBatch_parts seen).1
  rw [shape] at entryEq
  change run.state.entry = s.entry at entryEq
  have program : run.state.checked.program = attempt.program := by
    rw [shape]
    change CoreJS.Program.mk run.state.entry (run.state.parts.toList.flatMap _) = _
    rw [entryEq, state, parts]
  refine ⟨run, ok, state ▸ chose, log, state ▸ parts, ?_⟩
  change run.state.checked.program.loaded.flatMap _ = _
  rw [program]

end EsmSplit.Approaches.Operations.PreferredBranchProof
end
