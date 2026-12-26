module

public import Checker.Statement.Checkpoint
public import Checker.Startup.Reference

public section

namespace Debundle.Checker

open CoreJS CoreJS.LinkedBehavior

/-- Both programs reach the same state at the world and bound of the
normal startup. A common final state alone cannot recover pending jobs. -/
structure StartupAt (ps : List HostPromise) (before after : Program) (display : Display)
    (w : World) (fuel : Nat) : Prop where
  admitted : HostPromise.Worlds ps w
  checkpoint : beforeJobs w display fuel before = beforeJobs w display fuel after
  normal : ∃ final, Machine.runProgram w display fuel before = .ok () final ∧
    Machine.runProgram w display fuel after = .ok () final

/-- The CLI hides the chosen world and bound after checking both programs. -/
@[expose]
def MatchedStartup (ps : List HostPromise) (before after : Program) (display : Display) : Prop :=
  ∃ w fuel, StartupAt ps before after display w fuel

theorem StartupCompletes.transfer {ps before after display w fuel}
    (completed : StartupCompletes ps before display w fuel)
    (same : beforeJobs w display fuel before = beforeJobs w display fuel after) :
    StartupAt ps before after display w fuel := by
  obtain ⟨admitted, final, normal⟩ := completed
  exact ⟨admitted, same, final, normal, (MachineCheckpoint.transfer same).symm.trans normal⟩

end Debundle.Checker

end
