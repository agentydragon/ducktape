module

public import Operations.Machine.Schedule

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- A checked exchange can transport the whole checkpoint at every fuel.
Otherwise keep the script for a separate check at the startup bound. -/
inductive ExchangePlan (promises : List HostPromise) (source candidate : Program) where
  | machine (checked : MachineFamily.Checked source candidate)
  | conditional (proof : MachineFamily.CheckedFor (HostPromise.Worlds promises) source candidate)
      (work : MachineFamily.Prepared source candidate) (steps : SuspendExchange.PrefixPlan)
  | script (work : MachineFamily.Prepared source candidate) (steps : SuspendExchange.PrefixPlan)
  | initial (same : source = candidate)

/-- A capture conflict strips some promises before checking the exchange.
Transport only the resulting evidence, without rechecking the original list. -/
def ExchangePlan.mono {ps qs : List HostPromise} {p q : Program}
    (plan : ExchangePlan ps p q) (weaken : ∀ w, HostPromise.Worlds qs w → HostPromise.Worlds ps w) :
    ExchangePlan qs p q :=
  match plan with
  | .machine proof => .machine proof
  | .conditional proof work steps =>
    .conditional ⟨proof.sameExports, fun w hw => proof.before w (weaken w hw)⟩ work steps
  | .script work steps => .script work steps
  | .initial same => .initial same

end EsmSplit.Approaches.Operations

end
