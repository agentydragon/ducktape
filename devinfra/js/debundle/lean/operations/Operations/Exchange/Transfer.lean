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

def ExchangePlan.checkedFor? (plan : ExchangePlan ps p q) (pair : CheckedProbePair p q) :
    Option (PLift (MachineFamily.CheckedFor (HostPromise.Worlds ps) p q)) :=
  match plan with
  | .conditional proof .. => some ⟨proof⟩
  | _ => plan.machineRoute.checkedFor? ps pair

end EsmSplit.Approaches.Operations

end
