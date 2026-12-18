module

public import Operations.ScalarSchedule
public import Operations.ScalarStartup

public section

namespace EsmSplit.Approaches.Operations.ScalarJoined

open CoreJS CoreJS.LinkedBehavior ModuleFiles

/-- The program returned by the callback is the one reinstalled from this
tree. Its checkpoint and final state use the same world, display and fuel
as the normal source run. -/
structure Verified (input : GraphInput) (initial final : GraphState) (fuel : Nat) (tree : Readback) where
  program : Program
  installed : reinstall (GraphRealization.decode input final tree) final.templates = .ok program
  source : MachineStartup.Evidence [.ecmascript] initial.installed ScalarStartup.world final.startupDisplay fuel
  outcomes : Strength.Holds .allOutcomes (HostPromise.Worlds [.ecmascript]) initial.installed program
  checkpoint : beforeJobs ScalarStartup.world final.startupDisplay fuel program = .ok () source.evaluated
  normal : Machine.runProgram ScalarStartup.world final.startupDisplay fuel program = .ok () source.final

/-- Run inside the staging callback, before rename. The strict log is
still needed for realization. Both execution equalities come from checking
the linked source and the reinstalled candidate. -/
def verify {entry input initial log final}
    (initialized : GraphState.init [.ecmascript] entry input = .ok initial)
    (applied : applyAll (·.apply · []) initial log = .ok final)
    (fuel : Nat) (tree : Readback)
    (physical : GraphRealization.Checked input initial final tree) :
    Except String (Verified input initial final fuel tree) := do
  let ⟨q, installed, same⟩ ← (physical.strict initialized applied).output
  let links ← checkProbePair initial.installed q
  let ⟨schedule⟩ ← ScalarSchedule.check links
  let src ← ScalarStartup.source initial.installed final.startupDisplay fuel
  have proof := FixedLayout.published initialized applied physical
    (same ▸ schedule.exactLayout [.ecmascript]) src
    (same ▸ schedule.checkpoint ScalarStartup.world final.startupDisplay fuel)
  have facts := proof.2.2
  have result : Strength.Holds .allOutcomes (HostPromise.Worlds [.ecmascript]) initial.installed q ∧
      beforeJobs ScalarStartup.world final.startupDisplay fuel q = .ok () src.evaluated ∧
      Machine.runProgram ScalarStartup.world final.startupDisplay fuel q = .ok () src.final := by
    obtain ⟨candidate, read, _, _, behavior⟩ := facts
    exact Except.ok.inj (read.symm.trans installed) ▸ behavior
  return ⟨q, installed, src, result.1, result.2.1, result.2.2⟩

end EsmSplit.Approaches.Operations.ScalarJoined

end
