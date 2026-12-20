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

def step? {worlds : World → Prop} (ps : List HostPromise)
    (admit : ∀ w, worlds w → HostPromise.Worlds ps w)
    (s : State World.probe) (u : LinkedUnit) : Option (MachineDeclaration.BudgetFor worlds s u) := do
  if let some b := row? s u then
    return ⟨b.threshold, b.next, fun fuel w _ => b.run fuel w trivial⟩
  RecordRotation.readBudget? ps admit s u

/-- Compare the submitted orders, including all intermediate reads, rather
than selecting a proof by permutation shape. -/
def compareFor? {worlds : World → Prop} (ps : List HostPromise)
    (admit : ∀ w, worlds w → HostPromise.Worlds ps w)
    (s : State World.probe) (us vs : List LinkedUnit) :
    Option (PLift (MachineFamily.PrefixRuns worlds s us vs)) := do
  guard (unmatchedUnitIds us vs).isEmpty
  let _ ← ExchangeScript.planFor us vs
  let left ← MachinePrefix.prefixBudgetFor? (step? ps admit) s us
  let right ← MachinePrefix.prefixBudgetFor? (step? ps admit) s vs
  let ⟨_, machine⟩ ← MachinePrefix.compareBudgets? left right
  return ⟨fun w hw d n => machine w hw d (n+2)⟩

def noPromises (w : World) (_ : True) : HostPromise.Worlds [] w :=
  fun _ h => nomatch h

def compare? := compareFor? [] noPromises

def checkFor? {worlds : World → Prop} (ps : List HostPromise)
    (admit : ∀ w, worlds w → HostPromise.Worlds ps w) (work : MachineFamily.Prepared p q)
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (JointPlacement.Saved worlds work) := do
  let ⟨runs⟩ ← compareFor? ps admit work.pair.before.ready work.left work.right
  JointPlacement.finishMachineFor _ work boundary runs

def check? {p q : Program} := checkFor? (p := p) (q := q) [] noPromises

end EsmSplit.Approaches.Operations.Compose

end
