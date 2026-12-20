module

public import Operations.Arithmetic.Placement
public import Operations.Machine.CallRow
public import Operations.DenseDecision
public import Operations.ForwardedClosure
public import Operations.RecordRotation
public import Operations.Machine.RegExp
public import Operations.Machine.StringAppendPlacement
public import Operations.Machine.Prefix

public section

namespace EsmSplit.Approaches.Operations.Compose

open CoreJS CoreJS.LinkedBehavior

/-- Each step proves its exact exhaustion threshold and post-state in
the state produced by the previous step, regardless of syntax. -/
def row? (s : State World.probe) (u : LinkedUnit) : Option (MachineDeclaration.Budget s u) :=
  MachineDeclaration.scalar? s u <|> MachineDeclaration.varLiteral? s u <|>
    MachineDeclaration.function? s u <|> MachineStringAppendPlacement.retained? s u <|>
    ArithmeticPlacement.row? s u <|>
    DenseDecision.plainRow? s u <|> ForwardedClosure.step? s u <|>
    MachineObject.check? s u <|> MachineDeclaration.literalObject? s u <|>
    MachinePrefix.computed? s u <|> MachinePrefix.constantCall? s u <|> CallRow.check? s u

/-- A descriptor read contributes exactly the derived value, cost and
destination. No fact about a neighboring declaration is required. -/
private def capture? (ps : List HostPromise) (s : State World.probe) :
    (u : LinkedUnit) → Option (MachineDeclaration.BudgetFor (HostPromise.Worlds ps) s u)
  | (id,.decl kind x e,env) => do
    let c ← MachineIntrinsicBudget.capture? ps s env x e kind
    return ⟨c.source.cost+3, {s.assign c.dest c.source.value with region := 0}, by
      intro fuel w hw d
      have read := c.source.derivation.read (s := {linkState w d s with region := id+1})
        (HostPromise.intrinsics_worlds hw) (fun _ _ => rfl)
      exact MachineProjection.Reads.declarationBudget (s := linkState w d s) (id := id)
        read c.bound c.access.live fuel⟩
  | _ => none

def step? {worlds : World → Prop} (ps : List HostPromise)
    (admit : ∀ w, worlds w → HostPromise.Worlds ps w)
    (s : State World.probe) (u : LinkedUnit) : Option (MachineDeclaration.BudgetFor worlds s u) := do
  if let some b := row? s u then
    return ⟨b.threshold, b.next, fun fuel w _ => b.run fuel w trivial⟩
  if let some b := MachineRegExp.row? ps s u <|> capture? ps s u then
    return ⟨b.threshold, b.next, fun fuel w hw => b.run fuel w (admit w hw)⟩
  RecordRotation.readBudget? ps admit s u

/-- Compare the submitted orders, including all intermediate reads, rather
than selecting a proof by permutation shape. -/
def compareFor? {worlds : World → Prop} (ps : List HostPromise)
    (admit : ∀ w, worlds w → HostPromise.Worlds ps w)
    (s : State World.probe) (us vs : List LinkedUnit) :
    Option (PLift (∀ w, worlds w → ∀ d fuel, Machine.runUnits fuel us (linkState w d s) =
      Machine.runUnits fuel vs (linkState w d s))) := do
  guard (unmatchedUnitIds us vs).isEmpty
  let _ ← ExchangeScript.planFor us vs
  let left ← MachinePrefix.prefixBudgetFor? (step? ps admit) s us
  let right ← MachinePrefix.prefixBudgetFor? (step? ps admit) s vs
  let ⟨_, machine⟩ ← MachinePrefix.compareBudgets? left right
  return ⟨machine⟩

def noPromises (w : World) (_ : True) : HostPromise.Worlds [] w :=
  fun _ h => nomatch h

def compare? := compareFor? [] noPromises

def checkFor? {worlds : World → Prop} (ps : List HostPromise)
    (admit : ∀ w, worlds w → HostPromise.Worlds ps w) (work : MachineFamily.Prepared p q)
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (JointPlacement.Saved worlds work) := do
  let ⟨runs⟩ ← compareFor? ps admit work.pair.before.ready work.left work.right
  JointPlacement.finishMachineFor _ work boundary (fun w hw d n => runs w hw d (n+2))

def check? {p q : Program} := checkFor? (p := p) (q := q) [] noPromises

end EsmSplit.Approaches.Operations.Compose

end
