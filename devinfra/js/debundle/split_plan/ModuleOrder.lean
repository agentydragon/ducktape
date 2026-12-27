module


@[expose] public section
namespace SplitPlan

/-- Import traversal records discovery separately from module evaluation order. -/
structure VisitState where
  entered : List String := []
  postorder : List String := []

/-- Synchronous ES module evaluation visits imports depth-first in source order.
  A module runs after its dependencies. Recording entry before descent skips cycles.
  Fuel bounds the recursion depth. -/
def visitImports (imports : String → List String) :
    Nat → String → VisitState → VisitState
  | 0, _, state => state
  | fuel + 1, m, state =>
    if state.entered.contains m then state
    else
      let state := (imports m).foldl (fun state s => visitImports imports fuel s state)
        { state with entered := m :: state.entered }
      { state with postorder := state.postorder ++ [m] }

end SplitPlan

end
