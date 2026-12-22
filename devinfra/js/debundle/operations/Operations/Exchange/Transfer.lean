module

public import Operations.Machine.BeforeJobs
public import Operations.Machine.ExchangePlan

@[expose] public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

variable {ps : List HostPromise} {p q : Program}

/-- Without evidence for this host, replay a conditional exchange from
its prepared rows just like a script. -/
def ExchangePlan.machineRoute : ExchangePlan ps p q → MachineRoute p q
  | .machine checked => .certified checked
  | .conditional _ work plan => .script work plan
  | .observation _ _ work plan => .script work plan

/-- A script can justify one reached checkpoint. Only a certificate
covering every budget can skip that check in an admitted world. -/
def MachineRoute.checkedFor? (route : MachineRoute p q) (promises : List HostPromise)
    (pair : CheckedProbePair p q) :
    Option (PLift (MachineFamily.CheckedFor (HostPromise.Worlds promises) p q)) :=
  match route with
  | .certified checked => some ⟨checked.sameExports, fun w _ => checked.before w⟩
  | .ordered links saved => MachineFamily.orderedFor? promises links saved
  | .initial same => MachineFamily.initialFor? promises pair same
  | .linked _ | .script .. => none

/-- Exact exchanges carry a family for every admitted world. The observation
case only promises agreement through the first stop. -/
theorem ExchangePlan.family (plan : ExchangePlan ps p q) (level : plan.strength = .allOutcomes) :
    MachineFamily.CheckedFor (HostPromise.Worlds ps) p q := by
  cases plan with
  | machine checked => exact ⟨checked.sameExports, fun w _ => checked.before w⟩
  | conditional proof _ _ => exact proof
  | observation _ _ _ _ => contradiction

def ExchangePlan.checkedFor? (plan : ExchangePlan ps p q) :
    Option (PLift (MachineFamily.CheckedFor (HostPromise.Worlds ps) p q)) :=
  if h : plan.strength = .allOutcomes then some ⟨plan.family h⟩ else none

theorem ExchangePlan.checkedFor?_iff (plan : ExchangePlan ps p q) :
    plan.checkedFor?.isSome = true ↔ plan.strength = .allOutcomes := by
  by_cases h : plan.strength = .allOutcomes <;> simp [checkedFor?, h]

end EsmSplit.Approaches.Operations

end
