module

public import Operations.Graph.Realization
public import Operations.Graph.Trace
public import Operations.Machine.Schedule
public import Operations.Machine.StartupEvidence

public section

namespace EsmSplit.Approaches.Operations.InstalledStartup

open CoreJS CoreJS.LinkedBehavior ModuleFiles

/-- Execution on the program reinstalled from this tree. The caller checks
physical placement and identifies the selected attempt separately. -/
structure Receipt (ps : List HostPromise) (input : GraphInput) (initial final : GraphState)
    (tree : Readback) (w : World) (fuel : Nat) where
  program : Program
  installed : reinstall (GraphRealization.decode input final tree) final.templates = .ok program
  source : MachineStartup.Evidence ps initial.installed w final.startupDisplay fuel
  family : MachineFamily.CheckedFor (HostPromise.Worlds ps) initial.installed program
  checkpoint : beforeJobs w final.startupDisplay fuel program = .ok () source.evaluated
  normal : Machine.runProgram w final.startupDisplay fuel program = .ok () source.final

/-- Execution agreement for the installed program includes suspended jobs
at the original budget, even away from the selected normal startup. -/
theorem Receipt.outcomes {ps input initial final tree w fuel}
    (r : Receipt ps input initial final tree w fuel)
    (u : World) (hw : HostPromise.Worlds ps u) (d : Display) (n : Nat) :
    Machine.runProgram u d n initial.installed = Machine.runProgram u d n r.program :=
  MachineCheckpoint.transfer (r.family.before u hw d n)

/-- The normal source startup selects one checkpoint of the family for
the exact program reinstalled from this tree. -/
def Receipt.ofMachine {ps input initial final tree w fuel q}
    (installed : reinstall (GraphRealization.decode input final tree) final.templates = .ok q)
    (family : MachineFamily.CheckedFor (HostPromise.Worlds ps) initial.installed q)
    (src : MachineStartup.Evidence ps initial.installed w final.startupDisplay fuel) :
    Receipt ps input initial final tree w fuel :=
  let same := family.before w src.admitted final.startupDisplay fuel
  ⟨q, installed, src, family, same.symm.trans src.beforeJobs_eq, (MachineCheckpoint.transfer same).symm.trans src.normal⟩

end EsmSplit.Approaches.Operations.InstalledStartup

end
