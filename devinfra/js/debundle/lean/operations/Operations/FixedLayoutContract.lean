module

public import Operations.GraphRealization
public import Operations.GraphTrace
public import Operations.MachineStartupEvidence

public section

namespace EsmSplit.Approaches.Operations.FixedLayout

open CoreJS CoreJS.LinkedBehavior

/-- One selected entry in each installed graph. To cover several entries, supply
this contract for each pair of rooted programs. A start is the result of the
actual linker from its initial state, with that program's regions and the requested display.
Neither an arbitrary client heap nor a later client call is a startup. -/
structure Exact (ps : List HostPromise) (p q : Program) where
  pair : CheckedProbePair p q
  exports : SameExports p q
  checkpoint : ∀ w, HostPromise.Worlds ps w → ∀ d n, beforeJobs w d n p = beforeJobs w d n q

/-- The checkpoint includes the pending queue. Only normal evaluation starts
the production drain, so this also covers throws, stops and exhaustion. -/
theorem Exact.allOutcomes {ps p q} (c : Exact ps p q) :
    ∀ w, HostPromise.Worlds ps w → ∀ d n, Machine.runProgram w d n p = Machine.runProgram w d n q :=
  fun w hw d n => MachineCheckpoint.transfer (c.checkpoint w hw d n)

/-- Equality alone does not witness normal startup at the deployment budget. -/
theorem Exact.startup {ps p q w d k} (c : Exact ps p q)
    (src : MachineStartup.Evidence ps p w d k) :
    ∃ dst : MachineStartup.Evidence ps q w d k,
      dst.evaluated = src.evaluated ∧ dst.final = src.final ∧
      Machine.runProgram w d k q = .ok () src.final := by
  let dst := MachineStartup.carry src (c.pair.after.forWorld w d) (c.checkpoint w src.admitted d k)
  exact ⟨dst, rfl, rfl, dst.normal⟩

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
