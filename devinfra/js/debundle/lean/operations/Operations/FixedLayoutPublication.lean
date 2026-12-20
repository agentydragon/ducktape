module

public import Operations.FixedLayoutContract
public import Operations.Graph.Realization
public import Operations.Graph.Trace

public section

namespace EsmSplit.Approaches.Operations.FixedLayout

open CoreJS CoreJS.LinkedBehavior

/-- For a supplied checked readback, recover placement, scanned sites, import-write
accounting and reinstallation. The graph log supplies the original modules' live
exports independently of the selected entry in Exact. Startup uses the final display.
The caller must bind the input and operations to the frozen spec, verify the deployment
and staged paths/bytes, and justify any change from raw to installed source. -/
theorem published {ps entry input initial final ops existing tree w k}
    (initialized : GraphState.init ps entry input = .ok initial)
    (applied : applyAll (·.apply · existing) initial ops = .ok final)
    (readback : GraphRealization.Checked input initial final tree)
    (c : Exact ps initial.installed final.layout.installed)
    (src : MachineStartup.Evidence ps initial.installed w final.startupDisplay k) :
    LinkedInput.installTemplates initial.before initial.templates = .ok initial.installed ∧
    GraphRealization.Realized input initial final ops tree ∧
    ∃ q, reinstall (GraphRealization.decode input final tree) final.templates = .ok q ∧
      SameExports initial.installed q ∧ PreservesPublicExports initial.before.modules initial.installed q ∧
      (∀ world, HostPromise.Worlds ps world → ∀ d n,
        beforeJobs world d n initial.installed = beforeJobs world d n q) ∧
      (∀ world, HostPromise.Worlds ps world → ∀ d n,
        Machine.runProgram world d n initial.installed = Machine.runProgram world d n q) ∧
      beforeJobs w final.startupDisplay k q = .ok () src.evaluated ∧
      Machine.runProgram w final.startupDisplay k q = .ok () src.final := by
  obtain ⟨_, _, _, normal⟩ := c.startup src
  have artifact := readback.strict initialized applied
  exact ⟨GraphState.init_installation initialized, artifact, _, artifact.installed, c.exports,
    GraphState.applyAll_preservesPublicExports applied, c.checkpoint, c.allOutcomes,
    (c.checkpoint w src.admitted final.startupDisplay k).symm.trans src.beforeJobs_eq, normal⟩

end EsmSplit.Approaches.Operations.FixedLayout

end
