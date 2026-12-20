module

public import Operations.Arithmetic.Placement
public import Operations.DenseDecision
public import Operations.ForwardedClosure
public import Operations.RecordRotation
public import Operations.Machine.Prefix

public section

namespace EsmSplit.Approaches.Operations.Compose

open CoreJS CoreJS.LinkedBehavior

/-- Each step proves its exact exhaustion threshold and post-state in
the state produced by the previous step, regardless of syntax. -/
def row? (s : State World.probe) (u : LinkedUnit) : Option (MachineDeclaration.Budget s u) :=
  MachineDeclaration.scalar? s u <|> ArithmeticPlacement.row? s u <|>
    DenseDecision.plainRow? s u <|> ForwardedClosure.step? s u

/-- Compare the submitted orders, including all intermediate reads, rather
than selecting a proof by permutation shape. -/
def compare? (s : State World.probe) (us vs : List LinkedUnit) :
    Option (PLift (MachineFamily.PrefixRuns (fun _ => True) s us vs)) := do
  guard (unmatchedUnitIds us vs).isEmpty
  let _ ← ExchangeScript.planFor us vs
  let left ← MachinePrefix.prefixBudgetFor? row? s us
  let right ← MachinePrefix.prefixBudgetFor? row? s vs
  let ⟨_, machine⟩ ← MachinePrefix.compareBudgets? left right
  return ⟨fun w _ d n => machine w trivial d (n+2)⟩

def check? (work : MachineFamily.Prepared p q)
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (JointPlacement.Saved (fun _ => True) work) := do
  let ⟨runs⟩ ← compare? work.pair.before.ready work.left work.right
  JointPlacement.finishMachineFor _ work boundary runs

end EsmSplit.Approaches.Operations.Compose

end
