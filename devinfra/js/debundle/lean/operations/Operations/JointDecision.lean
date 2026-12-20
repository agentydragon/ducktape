module

public import Operations.ConstantCallPlacement
public import Operations.StaticSegment
public import Operations.Machine.Compose
public import Operations.Machine.Capture
public import Operations.PropertyRead

public section

namespace EsmSplit.Approaches.Operations.JointDecision

open CoreJS CoreJS.LinkedBehavior

/-- One certificate for the entire active prefix. Preserve the unconditional
proof when it suffices, even if the caller offered additional assumptions. -/
def exact? (ps : List HostPromise) (work : MachineFamily.Prepared p q)
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (JointPlacement.Saved (fun _ => True) work ⊕
      JointPlacement.Saved (HostPromise.Worlds ps) work) := do
  if let some saved := Compose.check? work boundary then return .inl saved
  guard (!ps.isEmpty)
  return .inr (← Compose.checkFor? ps (fun _ hw => hw) work boundary)

end EsmSplit.Approaches.Operations.JointDecision

end
