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
  | .script work plan => .script work plan
  | .initial same => .initial same

/-- A script can justify one reached checkpoint. Only a certificate
covering every budget can skip that check in an admitted world. -/
def ExchangePlan.checkedFor? (plan : ExchangePlan ps p q) (pair : CheckedProbePair p q) :
    Option (PLift (MachineFamily.CheckedFor (HostPromise.Worlds ps) p q)) :=
  match plan with
  | .machine checked => some ⟨checked.sameExports, fun w _ => checked.before w⟩
  | .conditional proof _ _ => some ⟨proof⟩
  | .initial same => MachineFamily.initialFor? ps pair same
  | .script .. => none

end EsmSplit.Approaches.Operations

end
