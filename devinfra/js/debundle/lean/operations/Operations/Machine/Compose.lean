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

def noPromises (w : World) (_ : True) : HostPromise.Worlds [] w :=
  fun _ h => nomatch h

private def additional? (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit) :=
  MachineRegExp.row? ps s u <|> capture? ps s u <|>
    RecordRotation.readBudget? ps (fun _ hw => hw) s u

/-- The tag is computed from the proof used, not the presence of promises
on the command line. A conditional row restricts the whole prefix. -/
abbrev Domain (ps : List HostPromise) (used : Bool) (w : World) :=
  used = true → HostPromise.Worlds ps w

private def step? (ps : List HostPromise) (s : State World.probe) (u : LinkedUnit) :
    Option ((used : Bool) × MachineDeclaration.BudgetFor (Domain ps used) s u) := do
  if let some b := row? s u then
    return ⟨false,b.threshold,b.next,fun fuel w _ => b.run fuel w trivial⟩
  if let some b := additional? [] s u then
    return ⟨false,b.threshold,b.next,fun fuel w _ => b.run fuel w (noPromises w trivial)⟩
  guard (!ps.isEmpty)
  let b ← additional? ps s u
  return ⟨true,b.threshold,b.next,fun fuel w hw => b.run fuel w (hw rfl)⟩

private def restrictPrefix {ps : List HostPromise} {s us} {a b : Bool}
    (budget : MachinePrefix.PrefixBudgetFor (Domain ps a) s us) (use : a = true → b = true) :
    MachinePrefix.PrefixBudgetFor (Domain ps b) s us :=
  ⟨budget.threshold, budget.next, fun fuel w hw => budget.run fuel w (fun h => hw (use h))⟩

def prefix? (ps : List HostPromise) (s : State World.probe) : (us : List LinkedUnit) →
    Option ((used : Bool) × MachinePrefix.PrefixBudgetFor (Domain ps used) s us)
  | [] => some ⟨false, .empty s⟩
  | u :: us => do
    let ⟨a, head⟩ ← step? ps s u
    let ⟨b, tail⟩ ← prefix? ps head.next us
    let first : MachineDeclaration.BudgetFor (Domain ps (a || b)) s u :=
      ⟨head.threshold,head.next,fun fuel w hw => head.run fuel w (fun h => hw (by simp [h]))⟩
    return ⟨a || b, .prepend first (restrictPrefix tail (fun h => by simp [h]))⟩

/-- Compare both submitted orders in the intersection of the domains
required by their steps. No prefix replay is needed to infer this domain. -/
def compareOrders? (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) :
    Option ((used : Bool) × PLift (∀ w, Domain ps used w → ∀ d fuel,
      Machine.runUnits fuel us (linkState w d s) = Machine.runUnits fuel vs (linkState w d s))) := do
  let ⟨a,l⟩ ← prefix? ps s us
  let ⟨b,r⟩ ← prefix? ps s vs
  let ⟨_, runs⟩ ← MachinePrefix.compareBudgets? (worlds := Domain ps (a || b))
    (restrictPrefix l (fun h => by simp [h])) (restrictPrefix r (fun h => by simp [h]))
  return ⟨a || b, ⟨runs⟩⟩

/-- Standalone callers supply raw rows, so check captures and multiplicities
here. The layout checker has already prepared both checks. -/
def inferRuns? (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) :
    Option ((used : Bool) × PLift (∀ w, Domain ps used w → ∀ d fuel,
      Machine.runUnits fuel us (linkState w d s) = Machine.runUnits fuel vs (linkState w d s))) := do
  guard (unmatchedUnitIds us vs).isEmpty
  let _ ← ExchangeScript.planFor us vs
  compareOrders? ps s us vs

def compareFor? {worlds : World → Prop} (ps : List HostPromise)
    (admit : ∀ w, worlds w → HostPromise.Worlds ps w)
    (s : State World.probe) (us vs : List LinkedUnit) :
    Option (PLift (∀ w, worlds w → ∀ d fuel, Machine.runUnits fuel us (linkState w d s) =
      Machine.runUnits fuel vs (linkState w d s))) := do
  let ⟨_, ⟨runs⟩⟩ ← inferRuns? ps s us vs
  return ⟨fun w hw => runs w (fun _ => admit w hw)⟩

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
