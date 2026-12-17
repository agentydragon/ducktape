module

public import Operations.Graph
public import EsmSplit.CoreJS.OrderedRunComparison

public section

/-! Recursive evaluator guarantees for clients of checked machine layouts. -/

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

variable {ps : List HostPromise} {a b : Program}

theorem MoveProof.holds (proof : MoveProof ps a b) :
    proof.strength.Holds (HostPromise.Worlds ps) a b := by
  cases proof with
  | ordered saved => exact fun w _ => saved.links.equalRuns w
  | behavioral _ holds _ => exact holds

theorem CheckedLayout.holds {ps baseline originals} (layout : CheckedLayout ps baseline originals) :
    layout.strength.Holds (HostPromise.Worlds ps) baseline layout.installed :=
  layout.proof.holds

/-- Every accepted operation, a batch included, preserves the original graph. -/
theorem GraphState.preservesBaseline (state : GraphState) :
    Preserves (HostPromise.Worlds state.promises) state.installed state.layout.installed :=
  state.layout.holds.preserves

end EsmSplit.Approaches.Operations

end
