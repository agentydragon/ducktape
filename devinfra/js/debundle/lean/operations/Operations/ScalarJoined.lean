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

/-- Package execution evidence for a prepared, reinstalled target. The caller
checks placement and staged files separately. No accepted operation log is
needed to transfer a normal run between the two installed programs. -/
def Verified.ofSchedule {input initial final fuel tree q}
    (installed : reinstall (GraphRealization.decode input final tree) final.templates = .ok q)
    {links : CheckedProbePair initial.installed q} {mode : ScalarSchedule.Mode}
    (schedule : ScalarSchedule.Witness links mode)
    (src : MachineStartup.Evidence [.ecmascript] initial.installed ScalarStartup.world final.startupDisplay fuel) :
    Verified input initial final fuel tree := by
  let c := schedule.exactLayout [.ecmascript]
  have result := ScalarStartup.transfer c src (schedule.checkpoint _ _ _)
  exact ⟨q, installed, src, c.allOutcomes, result.1, result.2.2⟩

/-- Run inside the staging callback, before rename. The strict log is
still needed for realization. Both execution equalities come from checking
the linked source and the reinstalled candidate. -/
def verify {entry input initial log final}
    (initialized : GraphState.init [.ecmascript] entry input = .ok initial)
    (applied : applyAll (·.apply · []) initial log = .ok final)
    (fuel : Nat) (tree : Readback)
    (physical : GraphRealization.Checked input initial final tree)
    (mode : ScalarSchedule.Mode := .full) :
    Except String (Verified input initial final fuel tree) := do
  let ⟨q, installed, _⟩ ← (physical.strict initialized applied).output
  let links ← checkProbePair initial.installed q
  let ⟨schedule⟩ ← ScalarSchedule.check links mode
  let src ← ScalarStartup.source initial.installed final.startupDisplay fuel
  return Verified.ofSchedule installed schedule src

end EsmSplit.Approaches.Operations.ScalarJoined

end
