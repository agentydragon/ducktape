module

public import Operations.Machine.Schedule

public section

namespace EsmSplit.Approaches.Operations.JointPlacement

open CoreJS CoreJS.LinkedBehavior

/-- Retain the machine certificate for the checked pair and world domain. -/
structure Saved (worlds : World → Prop) (work : MachineFamily.Prepared p q) : Type where
  boundary : MachineFamily.Boundary work.pair
  checked : MachineFamily.CheckedFor worlds p q

/-- Lift the prefix for these worlds to the full machine schedules. -/
def finishMachineFor (worlds : World → Prop) (work : MachineFamily.Prepared p q)
    (saved : Thunk (Option (PLift (MachineFamily.Boundary work.pair))))
    (machine : MachineFamily.PrefixRuns worlds work.pair.before.ready work.left work.right) :
    Option (Saved worlds work) := do
  let boundary ← saved.get
  let ⟨proof⟩ ← (MachineFamily.checkedLift work (some boundary)).toOption
  return ⟨boundary.down, proof.lift worlds machine⟩

end EsmSplit.Approaches.Operations.JointPlacement

end
