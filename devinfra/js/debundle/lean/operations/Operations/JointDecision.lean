module

public import Operations.ConstantCallPlacement
public import Operations.DenseDecision
public import Operations.ForwardedClosure
public import Operations.MachineRegExpDispatch
public import Operations.MachineStringAppendPlacement
public import Operations.StaticSegment
public import Operations.RecordScalar
public import Operations.RecordRotation
public import Operations.MachineCapture
public import Operations.ArithmeticPlacement
public import Operations.PropertyRead

public section

namespace EsmSplit.Approaches.Operations.JointDecision

open CoreJS CoreJS.LinkedBehavior

/-- Mixed plain records and arrays can cross several declarations. Require
the same linked units and compare both actual prefixes, including the two
fuel thresholds and the complete store. No spread or iterator is involved. -/
def aggregates? (work : MachineFamily.Prepared p q)
    (plan : Thunk (Option ExchangeScript.Plan))
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (JointPlacement.Saved (fun _ => True) work) := do
  guard (work.left.any (fun u => u.stmt matches .decl .const _ (.arr _)) &&
    work.left.any (fun u => u.stmt matches .decl .const _ (.obj _)))
  let _ ← plan.get
  guard (unmatchedUnitIds work.left work.right).isEmpty
  let start := work.pair.before.ready
  let ⟨_, _, _, _, _, ⟨left⟩⟩ ← DenseDecision.plainTrace? start work.left
  let ⟨_, _, _, _, _, ⟨right⟩⟩ ← DenseDecision.plainTrace? start work.right
  let ⟨_, runs⟩ := (← DenseDecision.pairTraces? left right).down
  return ← JointPlacement.finishMachineFor (fun _ => True) work boundary
    (fun w _ d fuel => runs w d (fuel+2))

def regexp? (ps : List HostPromise) (work : MachineFamily.Prepared p q) (plan : Thunk (Option (List Nat)))
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (JointPlacement.Saved (HostPromise.Worlds ps) work) := do
  -- All four cases keep the admitted-world budget and the original script.
  -- Each recognizer checks the actual prefix at its own arity and orientation.
  let finish := JointPlacement.finishMachineFor (HostPromise.Worlds ps) work boundary
  let hit ← MachineRegExp.dispatch? ps work.pair.before.ready work.left work.right plan
  match hit with
  | .direct swap => finish swap.machine
  | .factory swap => finish swap.machine
  | .directReader swap => finish swap.machine
  | .factoryReader swap => finish swap.machine

/-- A single exchange must be the last pair of the active cut. For a rotation
check the original declarations at each supplied position, in order. -/
def capture? (ps : List HostPromise) (work : MachineFamily.Prepared p q)
    (plan : Thunk (Option ExchangeScript.Plan))
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (JointPlacement.Saved (HostPromise.Worlds ps) work) := do
  guard (!ps.isEmpty && work.left.length ≥ 2)
  let steps ← plan.get
  let cut := work.left.length - 2
  match steps.take 2 with
  | [_, _] =>
    -- Restrict this placement to rotations involving an admitted global read.
    guard (work.left.any fun u =>
      u.stmt matches .decl _ _ (.get (.prim (.globalRef _) []) (.str _)))
    let ⟨script⟩ ← MachineCapture.script? ps work.pair.before.ready work.left work.right steps.toList
    return ← JointPlacement.finishMachineFor (HostPromise.Worlds ps) work boundary script.machine
  | [i] => guard (i == cut)
  | _ => none
  if cut == 0 then
    let (saved, _) ← PropertyRead.check? ps work boundary
    return saved
  let ⟨prefixed⟩ ← MachineCapture.prefixed? ps work.pair.before.ready work.left work.right
  return ← JointPlacement.finishMachineFor (HostPromise.Worlds ps) work boundary prefixed.machine

def append? (work : MachineFamily.Prepared p q) (plan : Thunk (Option (List Nat)))
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (JointPlacement.Saved (fun _ => True) work) := do
  let comparison ← MachineStringAppendPlacement.check? work.pair.before.ready work.left work.right plan
  return ← JointPlacement.finishMachineFor (fun _ => True) work boundary
    (fun w _ d n => comparison.machine w d (n+2))

/-- Passing a closure through an identity function does not execute its body.
Compare the allocation and parameter cell as part of the complete post-state. -/
def forwarded? (work : MachineFamily.Prepared p q)
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (JointPlacement.Saved (fun _ => True) work) := do
  match work.left with
  | [a,b] =>
    let forwards := fun u : LinkedUnit => u.stmt matches .decl .const _ (.call (.var _) [.func _])
    guard (forwards a || forwards b)
    let _ ← (MachineExchange.checkOrdered [b,a] work.right).toOption
    let l ← ForwardedClosure.check? work.pair.before.ready work.left
    let r ← ForwardedClosure.check? work.pair.before.ready work.right
    let ⟨_, machine⟩ ← MachinePrefix.compareBudgets? l.machine r.machine
    return ← JointPlacement.finishMachineFor (fun _ => True) work boundary
      (fun w _ d n => machine w trivial d (n+2))
  | _ => none

def lexical? (work : MachineFamily.Prepared p q)
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (JointPlacement.Saved (fun _ => True) work) := do
  let left ← MachinePrefix.lexicalBudget? work.pair.before.ready work.left
  let right ← MachinePrefix.lexicalBudget? work.pair.before.ready work.right
  let ⟨_, machine⟩ ← MachinePrefix.compareBudgets? left.toPrefixBudget right.toPrefixBudget
  return ← JointPlacement.finishMachineFor (fun _ => True) work boundary
    (fun w _ d n => machine w trivial d (n+2))

end EsmSplit.Approaches.Operations.JointDecision

end
