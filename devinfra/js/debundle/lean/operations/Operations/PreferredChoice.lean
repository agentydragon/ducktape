module

public import Operations.BatchSelection
public import Operations.SelectorReadback

public section
namespace EsmSplit.Approaches.Operations.PreferredChoice

open Resolved SelectorReadback

variable {s next : GraphState} {existing : List String}
  {ms : List MoveOperation} {rows : List (String × List String)} {order : BatchOrder}

/-- The selected request is supplied by the selector's own accepted log. -/
theorem state_of_picked {run : Selection s existing false} {flag : Bool}
    (batch : operations false run.steps.toList = [.batch ms rows order])
    (picked : BatchSelection.Picked s existing ms rows order (.ok (flag,next))) :
    run.state = next := by
  have applied : s.apply (.batch ms rows order) existing = .ok next :=
    (BatchSelection.erase picked).symm
  have ran := run.ran
  rw [batch] at ran
  have single := applyAll_snoc (applyAll_nil (fun (st : GraphState) (op : Operation) => st.apply op existing) s) applied
  exact Except.ok.inj (ran.symm.trans single)

/-- Reuse the cached plain resume from a separately needed inspection. No
evaluation of the retained plan and no comparison of installed syntax. -/
theorem selected_plain {run : Selection s existing false} {attempt}
    (batch : operations false run.steps.toList = [.batch ms rows order])
    (seen : s.inspectBatch existing ms rows order false = .ok attempt)
    (full : attempt.resume.get = .ok .allOutcomes) :
    BatchSelection.Picked s existing ms rows order (.ok (false,run.state)) ∧
      run.state.parts = attempt.parts ∧ run.state.layout.strength = .allOutcomes := by
  obtain ⟨next, chose, _, parts, level⟩ := BatchSelection.plain_full seen full
  rw [state_of_picked batch chose]
  exact ⟨chose, parts, level⟩

end EsmSplit.Approaches.Operations.PreferredChoice
end
