module

public import Checker.Machine.BeforeJobs
public import Checker.Machine.ExchangePlan

@[expose] public section

namespace Debundle.Checker

open CoreJS CoreJS.LinkedBehavior

variable {ps : List HostPromise} {p q : Program}

/-- Exact exchanges carry a family for every admitted world. The observation
case only promises agreement through the first stop. -/
theorem ExchangePlan.family (plan : ExchangePlan ps p q) (level : plan.strength = .allOutcomes) :
    MachineFamily.CheckedFor (HostPromise.Worlds ps) p q := by
  cases plan with
  | machine checked => exact ⟨checked.sameExports, fun w _ => checked.before w⟩
  | conditional proof => exact proof
  | observation _ _ => contradiction

def ExchangePlan.checkedFor? (plan : ExchangePlan ps p q) :
    Option (PLift (MachineFamily.CheckedFor (HostPromise.Worlds ps) p q)) :=
  if h : plan.strength = .allOutcomes then some ⟨plan.family h⟩ else none

theorem ExchangePlan.checkedFor?_iff (plan : ExchangePlan ps p q) :
    plan.checkedFor?.isSome = true ↔ plan.strength = .allOutcomes := by
  by_cases h : plan.strength = .allOutcomes <;> simp [checkedFor?, h]

end Debundle.Checker

end
