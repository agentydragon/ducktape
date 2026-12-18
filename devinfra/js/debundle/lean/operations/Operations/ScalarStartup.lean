module

public import Operations.FixedLayoutContract
public import EsmSplit.CoreJS.Runtime.ECMAScript.Startup

@[expose] public section

namespace EsmSplit.Approaches.Operations.ScalarStartup

open CoreJS CoreJS.LinkedBehavior

def world := HostPremises.ecmascript.specialize ECMAScriptStartup.world

/-- Use the selected presentation throughout. This fixture has no renames. -/
def source (p : Program) (d : Display) (fuel := 128) :
    Except String (MachineStartup.Evidence [.ecmascript] p world d fuel) := do
  unless d.isEmpty do throw "expected renames off"
  MachineStartup.produce [.ecmascript] p d fuel
    (HostPremises.ecmascript.satisfied_specialize ECMAScriptStartup.world)

/-- Preserve both the reached state (including the FIFO) and the outcome of
draining it with the original budget. No candidate run is required as a premise. -/
theorem transfer {p q : Program} {d : Display} {k : Nat}
    (c : FixedLayout.Exact [.ecmascript] p q)
    (src : MachineStartup.Evidence [.ecmascript] p world d k)
    (same : beforeJobs world d k p = beforeJobs world d k q) :
    beforeJobs world d k q = .ok () src.evaluated ∧
    Machine.drainJobs k k src.evaluated = .ok () src.final ∧
    Machine.runProgram world d k q = .ok () src.final := by
  obtain ⟨dst, evaluated, final, normal⟩ := c.startup src same
  exact ⟨by rw [dst.beforeJobs_eq, evaluated], by rw [← evaluated, ← final]; exact dst.drained, normal⟩

end EsmSplit.Approaches.Operations.ScalarStartup

end
