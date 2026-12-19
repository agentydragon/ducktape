module

public import Operations.OfferTree
public import Operations.CommonNext
public import Operations.PairedComparison

public section

namespace EsmSplit.Approaches.Operations.BatchSelection.OfferGraph

open CoreJS CoreJS.LinkedBehavior OfferTree

/-- The chosen plan and the graph installed for that very plan. -/
structure Installed (s : GraphState) (b : Batch) where
  winner : Accepted s b
  step : CommonNext.Step s b.moves winner.a.parts winner.a.candidate

def install {s b} (w : Accepted s b) : Installed s b :=
  let raw := (s.observeBeforeMotion_parts w.seen).1
  let place := s.observeBeforeMotion_placement w.seen
  ⟨w, CommonNext.construct s b.moves w.a.parts w.a.pair w.cert.motion
    (CommonValidator.readyOfCheck (PairedComparison.certify_motion w.certified)) w.cert.publicExports
    (by rw [← raw]; exact place.1) (by rw [← raw]; exact place.2)⟩

/-- Construct a graph only after alternative selection succeeds. -/
def run (s : GraphState) (b : Batch) : Decision (Installed s b) :=
  let decision := alternative (build s b)
  ⟨decision.path, decision.result.map install⟩

/-- Erasing graph construction returns the exact alternative winner or refusal. -/
theorem run_winner (s : GraphState) (b : Batch) :
    (run s b).result.map (·.winner) = (alternative (build s b)).result := by
  cases h : (alternative (build s b)).result <;> simp [run, h, Except.map, install]

/-- Keep the selector's reach diagnostic alongside the installed graph. -/
theorem run_path (s : GraphState) (b : Batch) :
    (run s b).path = (alternative (build s b)).path := by simp [run]

/-- A graph reached by the retained offer follows an actual plain refusal
on this same tree. Neither the original projection nor its continuation enters the proof. -/
theorem plainRefusedOfOffered {s b p k} (ready : build s b = .ready p k)
    (offered : (run s b).path = .offered) : ∃ why, p.alternative.get = .error why := by
  rw [run_path, ready] at offered
  exact ((offered_iff p k).mp offered).1

theorem Installed.fromPlan {s b} (i : Installed s b) :
    s.FromBatchPlan b.existing b.moves b.rows b.order i.winner.flag i.step.next.parts := by
  rw [i.step.settled]
  exact (s.observeBeforeMotion_parts i.winner.seen).2

end EsmSplit.Approaches.Operations.BatchSelection.OfferGraph
end
