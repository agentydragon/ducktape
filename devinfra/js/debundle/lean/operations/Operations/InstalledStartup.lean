module

public import Operations.FixedLayoutContract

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
  outcomes : Strength.Holds .allOutcomes (HostPromise.Worlds ps) initial.installed program
  checkpoint : beforeJobs w final.startupDisplay fuel program = .ok () source.evaluated
  normal : Machine.runProgram w final.startupDisplay fuel program = .ok () source.final

/-- Use the installation equality to require the very same target in
the evaluator proof and the machine checkpoint. The source evidence
includes the normal drain at this world, display and bound. -/
def Receipt.ofExact {ps input initial final tree w fuel q}
    (installed : reinstall (GraphRealization.decode input final tree) final.templates = .ok q)
    (layout : FixedLayout.Exact ps initial.installed q)
    (src : MachineStartup.Evidence ps initial.installed w final.startupDisplay fuel)
    (same : beforeJobs w final.startupDisplay fuel initial.installed =
      beforeJobs w final.startupDisplay fuel q) : Receipt ps input initial final tree w fuel :=
  ⟨q, installed, src, layout.allOutcomes, same.symm.trans src.beforeJobs_eq,
    (layout.startup src same).choose_spec.2.2⟩

end EsmSplit.Approaches.Operations.InstalledStartup

end
