module

public import Operations.Installed.Startup
public import Operations.Scalar.Schedule
public import Operations.Scalar.Startup

public section

namespace EsmSplit.Approaches.Operations.ScalarJoined

open CoreJS CoreJS.LinkedBehavior ModuleFiles

abbrev Verified (input : GraphInput) (initial final : GraphState) (fuel : Nat) (tree : Readback) :=
  InstalledStartup.Receipt [.ecmascript] input initial final tree ScalarStartup.world fuel

/-- Package execution evidence for a prepared, reinstalled target. The caller
checks placement and staged files separately. No accepted operation log is
needed to transfer a normal run between the two installed programs. -/
def Verified.ofSchedule {input initial final fuel tree q}
    (installed : reinstall (GraphRealization.decode input final tree) final.templates = .ok q)
    {links : CheckedProbePair initial.installed q} {mode : ScalarSchedule.Mode}
    (schedule : ScalarSchedule.Witness links mode)
    (src : MachineStartup.Evidence [.ecmascript] initial.installed ScalarStartup.world final.startupDisplay fuel) :
    Verified input initial final fuel tree :=
  InstalledStartup.Receipt.ofMachine installed ⟨schedule.aligned.exports, fun w _ => schedule.checkpoint w⟩ src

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
