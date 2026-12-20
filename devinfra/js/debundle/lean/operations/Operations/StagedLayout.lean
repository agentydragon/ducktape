module

public import Operations.Machine.Startup

public section

namespace EsmSplit.Approaches.Operations.MachineStartup.Staged

open CoreJS CoreJS.LinkedBehavior

variable {ps : List HostPromise} {p output : Program} {next : GraphState} {input tree w fuel}
    {src : Evidence ps p w next.startupDisplay fuel}

/-- Use the exact readback staged with the source run. A behavioral script
can transfer a checkpoint without supplying a family. -/
theorem exactLayout (staged : Staged input next tree src)
    (present : staged.family.isSome = true)
    (installed : reinstall (GraphRealization.decode input next tree) next.templates = .ok output) :
    MachineFamily.CheckedFor (HostPromise.Worlds ps) p output := by
  rw [Except.ok.inj (installed.symm.trans staged.installed)]
  exact (staged.family.get present).down

/-- Agreement through the drain includes stops at small budgets. The
separate source evidence supplies normal completion at the witnessed one. -/
theorem exactRuns (staged : Staged input next tree src)
    (present : staged.family.isSome = true)
    (installed : reinstall (GraphRealization.decode input next tree) next.templates = .ok output)
    (world : World) (admitted : HostPromise.Worlds ps world) (display : Display) (budget : Nat) :
    Machine.runProgram world display budget p = Machine.runProgram world display budget output :=
  MachineCheckpoint.transfer ((staged.exactLayout present installed).before world admitted display budget)

end EsmSplit.Approaches.Operations.MachineStartup.Staged

end
