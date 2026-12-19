module

public import Operations.StageChoice
import Operations.PreferredBranchProof
import all Operations.GraphTrace

namespace EsmSplit.Approaches.Operations.StageChoice

open Resolved SelectorReadback CoreJS CoreJS.LinkedBehavior ModuleFiles PreferredBranchProof

/-- Any positive promotion receipt identifies the actual selector batch,
including both normal startup cuts at its own display. -/
public theorem Bound.selected {s steps ms rows order a ps input tree w fuel}
    {run : InstalledStartup.Receipt ps input s (PreparedReadback.view s a.parts) tree w fuel}
    (h : Bound steps ms rows order a run) :
    ∃ sel : Selection s [] false,
      execute s [] false steps = .ok (sel, #[some (.allOutcomes, ms)]) ∧
      sel.steps = steps.toArray ∧ BatchSelection.Picked s [] ms rows order (.ok (false,sel.state)) ∧
      sel.state.layout.installed = run.program ∧
      sel.state.startupDisplay = (PreparedReadback.view s a.parts).startupDisplay ∧
      (∀ n, beforeJobs w sel.state.startupDisplay n s.installed =
        beforeJobs w sel.state.startupDisplay n sel.state.layout.installed) ∧
      beforeJobs w sel.state.startupDisplay fuel sel.state.layout.installed = .ok () run.source.evaluated ∧
      Machine.runProgram w sel.state.startupDisplay fuel sel.state.layout.installed = .ok () run.source.final := by
  obtain ⟨_, candidate, next, picked, _, parts, strength, installed⟩ :=
    BatchSelection.selectedReceipt h.seen h.full h.physical run
  obtain ⟨sel, ordinary, st, log⟩ := execute_picked h.nonempty h.operation picked
  rw [strength] at ordinary
  have display : sel.state.startupDisplay = (PreparedReadback.view s a.parts).startupDisplay := by
    simp only [GraphState.startupDisplay, PreparedReadback.view, st, parts]
  have target : sel.state.layout.installed = run.program := by rw [st]; exact installed
  have checkpoints := h.checkpoints
  exact ⟨sel, ordinary, log, st ▸ picked, target, display, by rw [display, target, candidate]; exact checkpoints,
    by rw [display, target]; exact run.checkpoint,
    by rw [display, target]; exact run.normal⟩

end EsmSplit.Approaches.Operations.StageChoice
