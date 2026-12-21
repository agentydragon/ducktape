module

public import Operations.ConstantCallPlacement
public import Operations.StaticSegment
public import Operations.Schedule.Prepare
public import Operations.Machine.Compose
public import Operations.Machine.Capture
public import Operations.PropertyRead

public section

namespace EsmSplit.Approaches.Operations.JointDecision

open CoreJS CoreJS.LinkedBehavior

/-- One certificate for the entire active prefix. Preserve the unconditional
proof when it suffices, even if the caller offered additional assumptions. -/
def exact? (ps : List HostPromise) {pair : CheckedProbePair p q} (prepared : Schedule.Preparation pair)
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary prepared.work.get.pair)))) :
    Option (JointPlacement.Saved (fun _ => True) prepared.work.get ⊕
      JointPlacement.Saved (HostPromise.Worlds ps) prepared.work.get) := do
  let work := prepared.work.get
  -- Without a checked suffix the compact plan describes the full schedules,
  -- not necessarily these slices. Leave it for replay and diagnostics.
  guard (work.suffix.get.isOk && prepared.changed.get.isNone)
  let _ ← prepared.compact.get
  let ⟨used, ⟨runs⟩⟩ ← Compose.compareOrders? ps work.pair.before.ready work.left work.right
  if h : used = true then
    return .inr (← JointPlacement.finishMachineFor (HostPromise.Worlds ps) work boundary
      (fun w hw d n => runs w (fun _ => hw) d (n+2)))
  else
    return .inl (← JointPlacement.finishMachineFor (fun _ => True) work boundary
      (fun w _ d n => runs w (fun required => (h required).elim) d (n+2)))

end EsmSplit.Approaches.Operations.JointDecision

end
