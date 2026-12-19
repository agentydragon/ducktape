module

public import Operations.KeptCrossing
public import Operations.MachineLiveBindings
public import Operations.MachinePrivateReset
public import Operations.MachineRegionExchange

public section

namespace EsmSplit.Approaches.Operations.LinkedExchange

open CoreJS CoreJS.LinkedBehavior MachineExchange

/-- Select one rule for the authored crossing. A reset opposite a call
needs isolation, not the ordinary writable-destination check. -/
def step? (ready : State World.probe) (pre : List LinkedUnit) (a b : LinkedUnit) :
    Option (PLift (PairAt (fun w s => ∃ d, s = linkState w d ready) pre a b)) :=
  match a.stmt, b.stmt with
  | .decl .var _ .undef, .decl _ _ (.call ..)
  | .decl _ _ (.call ..), .decl .var _ .undef => do
    let ⟨pair⟩ ← MachinePrivateReset.pair? ready pre a b
    return ⟨by
      intro w n s start mid ran
      obtain ⟨d,rfl⟩ := start
      exact pair w d n mid ran⟩
  | .decl _ _ (.call ..), _
  | _, .decl _ _ (.call ..) => KeptCrossing.step? ready pre a b
  | .decl _ _ (.arr _), _ | _, .decl _ _ (.arr _)
  | .decl _ _ (.prim (.sparseArray _) _), _
  | _, .decl _ _ (.prim (.sparseArray _) _) => MachineRegionExchange.step? ready pre a b
  | _, _ => MachineLiveBindings.linkedStep? ready pre a b

end EsmSplit.Approaches.Operations.LinkedExchange
end
