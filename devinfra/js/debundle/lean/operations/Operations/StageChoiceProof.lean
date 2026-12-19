module

public import Operations.StageChoice
import Operations.PreferredBranchProof
import all Operations.GraphTrace

namespace EsmSplit.Approaches.Operations.StageChoice

open Resolved SelectorReadback CoreJS CoreJS.LinkedBehavior ModuleFiles PreferredBranchProof

/-- Any positive promotion receipt identifies the actual preferred selection,
including both normal startup cuts at its own display. -/
public theorem Bound.selected {s chunks steps ms rows order a ps input tree w fuel}
    {run : InstalledStartup.Receipt ps input s (PreparedReadback.view s a.parts) tree w fuel}
    (h : Bound chunks steps ms rows order a run) :
    ∃ sel : Selection s [] false,
      executePreferred s [] false chunks steps = .ok (sel, #[some (.allOutcomes, ms)]) ∧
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
  have pref : executePreferred s [] false chunks steps = .ok (sel, #[some (next.layout.strength, ms)]) := by
    obtain ⟨gate⟩ := h.ordinary
    cases gate with
    | absent noneOffered => exact no_proposal ordinary noneOffered
    | missed offered miss => exact original_on_miss ordinary offered miss
    | equivalent offered op =>
      by_cases same : sel.state.startupUnits = s.startupUnits
      · exact ordinary_ordered ordinary same
      obtain ⟨other, ran, state, _⟩ := execute_picked (by simp) op picked
      apply original_on_miss ordinary offered
      intro r ls ok
      rw [ran] at ok
      cases ok
      rwa [state, ← st]
  rw [strength] at pref
  have display : sel.state.startupDisplay = (PreparedReadback.view s a.parts).startupDisplay := by
    simp only [GraphState.startupDisplay, PreparedReadback.view, st, parts]
  have target : sel.state.layout.installed = run.program := by rw [st]; exact installed
  have checkpoints := h.checkpoints
  exact ⟨sel, pref, log, st ▸ picked, target, display, by rw [display, target, candidate]; exact checkpoints,
    by rw [display, target]; exact run.checkpoint,
    by rw [display, target]; exact run.normal⟩

end EsmSplit.Approaches.Operations.StageChoice
