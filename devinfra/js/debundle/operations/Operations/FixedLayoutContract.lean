module

public import Operations.Machine.StartupEvidence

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

end EsmSplit.Approaches.Operations.FixedLayout

end
