module

public import Checker.Statement.Checkpoint
public import Checker.Startup.Reference

public section

namespace Debundle.Checker

open CoreJS CoreJS.LinkedBehavior

/-- Both programs reach the same state in the world of the normal startup, each
within some bound. A common final state alone cannot recover pending jobs. -/
structure StartupAt (ps : List HostPromise) (before after : Program) (display : Display)
    (w : World) (fuel : Nat) : Prop where
  admitted : HostPromise.Worlds ps w
  checkpoint : ∃ paused, beforeJobs w display fuel before = .ok () paused ∧ StartupEnds w display after (.ok () paused)
  normal : ∃ final, Machine.runProgram w display fuel before = .ok () final ∧
    Machine.Suspending.Ends w display after (.ok () final)

/-- The CLI hides the chosen world and bound after checking both programs. -/
@[expose]
def MatchedStartup (ps : List HostPromise) (before after : Program) (display : Display) : Prop :=
  ∃ w fuel, StartupAt ps before after display w fuel

theorem StartupCompletes.transfer {ps before after display w fuel}
    (completed : StartupCompletes ps before display w fuel)
    (same : ∀ r, StartupEnds w display before r → StartupEnds w display after r) :
    StartupAt ps before after display w fuel := by
  obtain ⟨admitted, final, normal⟩ := completed
  refine ⟨admitted, ?_, final, normal, MachineCheckpoint.transfer same ⟨fuel, normal, nofun⟩⟩
  rw [MachineCheckpoint.finish] at normal
  cases start : beforeJobs w display fuel before with
  | ok a paused => exact ⟨paused, rfl, same _ ⟨fuel, start, nofun⟩⟩
  | _ => rw [start] at normal; cases normal

end Debundle.Checker

end
