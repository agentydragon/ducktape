module

public import Operations.MachineStartup
import Operations.LegacyHolds

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

variable {state next : GraphState} {ops : List Operation} {existing : List String}
  {levels : Array (Option Level)} {refused : List LogRefusal}

/-- The accepted log supplies the evaluator guarantee independently of
the suspended machine's frames, job queue and resumption. -/
theorem SuspendExchange.exactLayout
    (log : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused))
    (strength : next.layout.strength = .allOutcomes) :
    Strength.Holds .allOutcomes (HostPromise.Worlds next.promises) state.installed next.layout.installed := by
  rw [← GraphState.applyKeepGoing_baseline log, ← strength]
  exact next.layout.holds

/-- Recover the original promise profile for the staged source. This
uses the log's layout claim, not equality at one machine checkpoint. -/
theorem MachineStartup.Staged.exactLayout {ps entry input tree w fuel}
    {src : MachineStartup.Evidence ps state.installed w next.startupDisplay fuel}
    (staged : MachineStartup.Staged input next tree src)
    (initialized : GraphState.init ps entry input = .ok state)
    (log : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (state, #[]) ops =
      ((next, levels), refused)) :
    Strength.Holds .allOutcomes (HostPromise.Worlds ps) state.installed next.layout.installed := by
  have promises := (GraphState.applyKeepGoing_context log).2.trans (GraphState.init_promises initialized)
  rw [← promises]
  exact SuspendExchange.exactLayout log staged.strength

end EsmSplit.Approaches.Operations

end
