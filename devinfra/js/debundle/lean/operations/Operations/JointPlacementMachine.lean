module

public import Operations.MachineSchedule

public section

namespace EsmSplit.Approaches.Operations.JointPlacement

open CoreJS CoreJS.LinkedBehavior

/-- The checked suffix and first transition can be reused for the evaluator
proof without repeating either check. -/
structure Saved (worlds : World → Prop) (work : MachineFamily.Prepared p q) : Type where
  boundary : MachineFamily.Boundary work.pair
  prefixLift : MachineFamily.PrefixLift work
  checked : MachineFamily.CheckedFor worlds p q

/-- Lift the prefix for these worlds to the full machine schedules. -/
def finishMachineFor (worlds : World → Prop) (work : MachineFamily.Prepared p q)
    (saved : Thunk (Option (PLift (MachineFamily.Boundary work.pair))))
    (machine : MachineFamily.PrefixRuns worlds work.pair.before.ready work.left work.right) :
    Option (Saved worlds work) := do
  let boundary ← saved.get
  let ⟨proof⟩ ← (MachineFamily.checkedLift work (some boundary)).toOption
  return ⟨boundary.down, proof, proof.lift worlds machine⟩

end EsmSplit.Approaches.Operations.JointPlacement

end
