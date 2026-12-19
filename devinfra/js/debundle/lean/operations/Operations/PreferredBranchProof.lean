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
  {chunks : List ChunkPlacement}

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

/-- Tie priority: even an ordered source-order offer is irrelevant once the
ordinary run is ordered. No hypothesis or evaluation of that offer is needed. -/
theorem ordinary_ordered {run : Selection s existing false} {levels}
    (ok : execute s existing false steps = .ok (run,levels))
    (same : run.state.startupUnits = s.startupUnits) :
    executePreferred s existing false chunks steps = .ok (run,levels) := by
  simp [executePreferred, ok, same]

/-- Only a refused or unordered original opens the second outer branch. The
winning request is the single converted proposal, even if both installations
happen to be equal. -/
theorem proposal_ordered {proposal parts} {run : Selection s existing false} {levels}
    (miss : ∀ r ls, execute s existing false steps = .ok (r,ls) → r.state.startupUnits ≠ s.startupUnits)
    (offered : sourceOrder? s existing chunks steps = some (proposal,parts))
    (ok : execute s existing false [proposal] = .ok (run,levels))
    (same : run.state.startupUnits = s.startupUnits) :
    executePreferred s existing false chunks steps = .ok (run,levels) := by
  cases ordinary : execute s existing false steps with
  | error e => simp [executePreferred, ordinary, offered, ok, same, pure, Except.pure]
  | ok v =>
    obtain ⟨r, ls⟩ := v
    simp [executePreferred, ordinary, miss r ls ordinary, offered, ok, same, pure, Except.pure]

theorem no_proposal {answer} (ord : execute s existing false steps = answer)
    (noneOffered : sourceOrder? s existing chunks steps = none) :
    executePreferred s existing false chunks steps = answer := by
  cases answer with
  | error e => simp [executePreferred, ord, noneOffered]
  | ok v => obtain ⟨r,ls⟩ := v; by_cases eq : r.state.startupUnits = s.startupUnits <;>
      simp [executePreferred, ord, eq, noneOffered]

/-- A failed or unordered second offer cannot displace an ordinary success. -/
theorem original_on_miss {run : Selection s existing false} {levels proposal parts}
    (ok : execute s existing false steps = .ok (run,levels))
    (offered : sourceOrder? s existing chunks steps = some (proposal,parts))
    (miss : ∀ r ls, execute s existing false [proposal] = .ok (r,ls) → r.state.startupUnits ≠ s.startupUnits) :
    executePreferred s existing false chunks steps = .ok (run,levels) := by
  by_cases eq : run.state.startupUnits = s.startupUnits
  · exact ordinary_ordered ok eq
  cases tried : execute s existing false [proposal] with
  | error e => simp [executePreferred, ok, eq, offered, tried]
  | ok v => obtain ⟨r,ls⟩ := v
            simp [executePreferred, ok, eq, offered, tried, miss r ls tried]

/-- Which resolved request reaches the ordered-success gate. The ordinary
case needs no facts about an alternative; the proposal case must justify
why the ordinary result did not return early. -/
inductive Offer (s : GraphState) (existing : List String) (chunks : List ChunkPlacement)
    (original : List Step) : List Step → Prop
  | ordinary : Offer s existing chunks original original
  | proposal {p parts} :
      (∀ r ls, execute s existing false original = .ok (r,ls) → r.state.startupUnits ≠ s.startupUnits) →
      sourceOrder? s existing chunks original = some (p,parts) →
      Offer s existing chunks original [p]

/-- One plain receipt at a reached offer suffices. Check order on the
inspected program; the caller never has to run execute on this offer, or
evaluate a second resume to identify the preferred result. -/
theorem preferred_plain {ps entry input effective attempt}
    (initial : GraphState.init ps entry input = .ok s)
    (gate : Offer s existing chunks steps effective)
    (ne : effective ≠ []) (op : Step.batch effective = .batch ms rows order)
    (seen : s.inspectBatch existing ms rows order false = .ok attempt)
    (full : attempt.resume.get = .ok .allOutcomes)
    (ordered : attempt.program.loaded.flatMap (fun m => m.body.map Prod.fst) = s.startupUnits) :
    ∃ run : Selection s existing false,
      executePreferred s existing false chunks steps = .ok (run, #[some (.allOutcomes, ms)]) ∧
      BatchSelection.Picked s existing ms rows order (.ok (false,run.state)) ∧
      run.steps = effective.toArray ∧ run.state.parts = attempt.parts ∧
      run.state.startupUnits = s.startupUnits := by
  obtain ⟨run, executed, picked, log, parts, units⟩ := plain_execution initial ne op seen full
  have same := units.trans ordered
  refine ⟨run, ?_, picked, log, parts, same⟩
  cases gate with
  | ordinary => exact ordinary_ordered executed same
  | proposal miss offer => exact proposal_ordered miss offer executed same

end EsmSplit.Approaches.Operations.PreferredBranchProof
end
