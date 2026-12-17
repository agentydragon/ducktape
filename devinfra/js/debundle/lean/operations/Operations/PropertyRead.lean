module

public import Operations.JointPlacementMachine
public import Operations.MachineCapture

public section

namespace EsmSplit.Approaches.Operations.PropertyRead

open CoreJS CoreJS.LinkedBehavior

structure Rows (ps : List HostPromise) (ready : State World.probe) (us vs : List LinkedUnit) : Prop where
  comparison : MachineCapture.Comparison ps ready us vs

/-- Publish the checked machine exchange of a direct property capture and a
literal lexical declaration. Numeric markers have their own earlier route. -/
def check? (ps : List HostPromise) (work : MachineFamily.Prepared p q)
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (JointPlacement.Saved (HostPromise.Worlds ps) work ×
      PLift (Rows ps work.pair.before.ready work.left work.right)) := do
  let ⟨comparison⟩ ← MachineCapture.comparedWith? (fun k e => !(k == .var && (e matches .num _))) ps
    work.pair.before.ready work.left work.right
  let saved ← JointPlacement.finishMachineFor (HostPromise.Worlds ps) work boundary comparison.machine
  return (saved, ⟨⟨comparison⟩⟩)

end EsmSplit.Approaches.Operations.PropertyRead

end
