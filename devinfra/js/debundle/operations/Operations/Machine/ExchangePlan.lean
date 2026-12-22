module

public import Operations.Machine.Schedule
public import EsmSplit.CoreJS.Equivalence.SuspendingEquivalence

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- A checked exchange has exactly one semantic witness. A script is
only a bounded replay request, never a verdict on its own. -/
inductive ExchangePlan (promises : List HostPromise) (source candidate : Program) where
  | machine (checked : MachineFamily.Checked source candidate)
  | conditional (proof : MachineFamily.CheckedFor (HostPromise.Worlds promises) source candidate)
      (work : MachineFamily.Prepared source candidate) (steps : SuspendExchange.PrefixPlan)
  | observation (exported : SameExports source candidate)
      (same : Machine.Suspending.Equivalent .upToStop (HostPromise.Worlds promises) source candidate)
      (work : MachineFamily.Prepared source candidate) (steps : SuspendExchange.PrefixPlan)

variable {ps : List HostPromise} {p q : Program}

@[expose]
def ExchangePlan.strength : ExchangePlan ps p q → Strength
  | .machine _ | .conditional .. => .allOutcomes
  | .observation .. => .upToStop

theorem ExchangePlan.exports (plan : ExchangePlan ps p q) : SameExports p q := by
  cases plan with
  | machine checked => exact checked.sameExports
  | conditional checked _ _ => exact checked.sameExports
  | observation exported _ _ _ => exact exported

/-- A capture conflict strips some promises before checking the exchange.
Transport only the resulting evidence, without rechecking the original list. -/
def ExchangePlan.mono {ps qs : List HostPromise} {p q : Program}
    (plan : ExchangePlan ps p q) (weaken : ∀ w, HostPromise.Worlds qs w → HostPromise.Worlds ps w) :
    ExchangePlan qs p q :=
  match plan with
  | .machine proof => .machine proof
  | .conditional proof work steps =>
    .conditional ⟨proof.sameExports, fun w hw => proof.before w (weaken w hw)⟩ work steps
  | .observation exported same work steps => .observation exported (same.mono weaken) work steps

end EsmSplit.Approaches.Operations

end
