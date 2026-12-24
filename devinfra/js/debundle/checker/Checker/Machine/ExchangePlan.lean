module

public import Checker.Machine.Schedule
public import EsmSplit.CoreJS.Equivalence.SuspendingEquivalence

public section

namespace Debundle.Checker

open CoreJS CoreJS.LinkedBehavior

/-- A checked exchange has exactly one semantic witness. -/
inductive ExchangePlan (promises : List HostPromise) (source candidate : Program) where
  | machine (checked : MachineFamily.Checked source candidate)
  | conditional (proof : MachineFamily.CheckedFor (HostPromise.Worlds promises) source candidate)
  | observation (exported : SameExports source candidate)
      (same : Machine.Suspending.Equivalent .upToStop (HostPromise.Worlds promises) source candidate)

variable {ps : List HostPromise} {p q : Program}

@[expose]
def ExchangePlan.strength : ExchangePlan ps p q → Strength
  | .machine _ | .conditional .. => .allOutcomes
  | .observation .. => .upToStop

theorem ExchangePlan.exports (plan : ExchangePlan ps p q) : SameExports p q := by
  cases plan with
  | machine checked => exact checked.sameExports
  | conditional checked => exact checked.sameExports
  | observation exported _ => exact exported

/-- A capture conflict strips some promises before checking the exchange.
Transport only the resulting evidence, without rechecking the original list. -/
def ExchangePlan.mono {ps qs : List HostPromise} {p q : Program}
    (plan : ExchangePlan ps p q) (weaken : ∀ w, HostPromise.Worlds qs w → HostPromise.Worlds ps w) :
    ExchangePlan qs p q :=
  match plan with
  | .machine proof => .machine proof
  | .conditional proof => .conditional ⟨proof.sameExports, fun w hw => proof.before w (weaken w hw)⟩
  | .observation exported same => .observation exported (same.mono weaken)

end Debundle.Checker

end
