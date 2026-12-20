module

public import Operations.Machine.Outer.Publication
public import Operations.Machine.PresentedCall
public import Operations.SharedPresentation

public section

namespace EsmSplit.Approaches.Operations.SharedPresentation

open CoreJS CoreJS.LinkedBehavior ModuleFiles StartupPresentation

variable {p : CallableReceiver.Plan} {tree : Readback} {unit : Nat}

/-- A helper can inspect the verified spelling during startup. The ordered
outer-call check transfers that dispatch with its actual budget. Normal
completion then drains identical job queues on the two installations. -/
theorem presented_eq (c : Checked p tree unit)
    (pair : CheckedProbePair p.final.installed p.final.layout.installed)
    (ready : MachineOuter.Ready p.final.installed p.final.layout.installed)
    (w : World) (fuel : Nat) :
    let start := machineRun (some c.source) w p.final.startupDisplay fuel
    start p.initial.installed = start p.final.layout.installed := by
  let l := pair.before.forWorld w p.final.startupDisplay
  let r := pair.after.forWorld w p.final.startupDisplay
  rw [← (GraphState.applyAll_context p.moved).1]
  simp only [machineRun, M.bind_apply, l.equation, r.equation, ready.runs l r]

/-- Inspect the live export on the same machine state that took the
source-sensitive branch, including the state retained by a user throw. -/
def inspectPresented (c : Checked p tree unit) (w : World) (fuel : Nat) (name : String) :
    Except String (Client c w (machineRun (some c.source) w p.final.startupDisplay fuel) name) := do
  let original ← p.final.originalLink
  let pair : CheckedProbePair p.final.installed p.final.layout.installed :=
    ⟨original.link, ← p.final.layout.link⟩
  let ⟨ready⟩ ← MachineOuter.check c.placement.links pair
  inspectWith c _ (presented_eq c pair ready w fuel) name

end EsmSplit.Approaches.Operations.SharedPresentation

end
