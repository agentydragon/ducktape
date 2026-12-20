module

public import Operations.ConstantCallPlacement
public import Operations.Machine.RegExpDispatch
public import Operations.Machine.StringAppendPlacement
public import Operations.StaticSegment
public import Operations.Machine.Compose
public import Operations.Machine.Capture
public import Operations.PropertyRead

public section

namespace EsmSplit.Approaches.Operations.JointDecision

open CoreJS CoreJS.LinkedBehavior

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

end EsmSplit.Approaches.Operations.JointDecision

end
