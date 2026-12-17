module

public import Operations.ConstantCallPlacement
public import Operations.MachineRegExpDispatch
public import Operations.MachineStringAppendPlacement
public import Operations.RecordScalar
public import Operations.RecordRotation
public import Operations.MachineCapture

public section

namespace EsmSplit.Approaches.Operations.JointDecision

open CoreJS CoreJS.LinkedBehavior

/-- What the checker learned about the original prefixes. Keep the world
condition on the capture whose descriptor was resolved in that world. -/
inductive Prefix (work : MachineFamily.Prepared p q) : (World → Prop) → Prop where
  | constant (rows : ConstantCallPlacement.Exchange work.pair.before.ready work.left work.right) :
      Prefix work (fun _ => True)
  | factory {ps : List HostPromise}
      (rows : MachineRegExp.FactorySwap ps work.pair.before.ready work.left work.right) :
      Prefix work (HostPromise.Worlds ps)
  | recordScalar (rows : RecordScalar.Witness work.pair.before.ready work.left work.right) :
      Prefix work (fun _ => True)
  | record {ps : List HostPromise}
      (rows : RecordRotation.Comparison ps work.pair.before.ready work.left work.right) :
      Prefix work (HostPromise.Worlds ps)
  | directReader {ps : List HostPromise}
      (rows : MachineRegExp.DirectReader ps work.pair.before.ready work.left work.right) :
      Prefix work (HostPromise.Worlds ps)
  | factoryReader {ps : List HostPromise}
      (rows : MachineRegExp.FactoryReader ps work.pair.before.ready work.left work.right) :
      Prefix work (HostPromise.Worlds ps)
  | regexp {ps : List HostPromise}
      (rows : MachineRegExp.DirectSwap ps work.pair.before.ready work.left work.right) :
      Prefix work (HostPromise.Worlds ps)
  | capture {ps : List HostPromise}
      (rows : MachineCapture.Comparison ps work.pair.before.ready work.left work.right) :
      Prefix work (HostPromise.Worlds ps)
  | prefixedCapture {ps : List HostPromise}
      (rows : MachineCapture.Prefixed ps work.pair.before.ready work.left work.right) :
      Prefix work (HostPromise.Worlds ps)
  | append (rows : MachineStringAppendPlacement.Comparison work.pair.before.ready work.left work.right) :
      Prefix work (fun _ => True)
  | lexical {next : State World.probe} {leftKnown rightKnown : List Addr}
      (left : MachinePrefix.Lexical work.pair.before.ready [] work.left next leftKnown)
      (right : MachinePrefix.Lexical work.pair.before.ready [] work.right next rightKnown)
      (empty : work.left.isEmpty = work.right.isEmpty) : Prefix work (fun _ => True)

/-- The machine lift and the prefix comparison name the same prepared cut. -/
structure Placement (worlds : World → Prop) (work : MachineFamily.Prepared p q) where
  saved : JointPlacement.Saved worlds work
  rows : Prefix work worlds

def regexp? (ps : List HostPromise) (work : MachineFamily.Prepared p q) (plan : Thunk (Option (List Nat)))
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (Placement (HostPromise.Worlds ps) work) := do
  -- All four cases keep the admitted-world budget and the original script.
  -- Each recognizer checks the actual prefix at its own arity and orientation.
  let finish (rows : Prefix work (HostPromise.Worlds ps))
      (runs : MachineFamily.PrefixRuns (HostPromise.Worlds ps) work.pair.before.ready work.left work.right) := do
    let saved ← JointPlacement.finishMachineFor (HostPromise.Worlds ps) work boundary runs
    return (⟨saved, rows⟩ : Placement (HostPromise.Worlds ps) work)
  let hit ← MachineRegExp.dispatch? ps work.pair.before.ready work.left work.right plan
  match hit with
  | .direct swap => finish (.regexp swap) swap.machine
  | .factory swap => finish (.factory swap) swap.machine
  | .directReader swap => finish (.directReader swap) swap.machine
  | .factoryReader swap => finish (.factoryReader swap) swap.machine

def capture? (ps : List HostPromise) (work : MachineFamily.Prepared p q)
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (Placement (HostPromise.Worlds ps) work) := do
  let ready := work.pair.before.ready
  if let some ⟨comparison⟩ := MachineCapture.compared? ps ready work.left work.right then
    let saved ← JointPlacement.finishMachineFor (HostPromise.Worlds ps) work boundary comparison.machine
    return ⟨saved, .capture comparison⟩
  let ⟨prefixed⟩ ← MachineCapture.prefixed? ps ready work.left work.right
  let saved ← JointPlacement.finishMachineFor (HostPromise.Worlds ps) work boundary prefixed.machine
  return ⟨saved, .prefixedCapture prefixed⟩

def append? (work : MachineFamily.Prepared p q) (plan : Thunk (Option (List Nat)))
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (Placement (fun _ => True) work) := do
  let comparison ← MachineStringAppendPlacement.check? work.pair.before.ready work.left work.right plan
  let saved ← JointPlacement.finishMachineFor (fun _ => True) work boundary
    (fun w _ d n => comparison.machine w d (n+2))
  return ⟨saved, .append comparison⟩

def lexical? (work : MachineFamily.Prepared p q)
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (Placement (fun _ => True) work) := do
  let left ← MachinePrefix.lexicalBudget? work.pair.before.ready work.left
  let right ← MachinePrefix.lexicalBudget? work.pair.before.ready work.right
  let ⟨same, machine⟩ ← MachinePrefix.compareBudgets? left.toPrefixBudget right.toPrefixBudget
  let .isTrue empty := (inferInstance : Decidable (work.left.isEmpty = work.right.isEmpty)) | none
  let saved ← JointPlacement.finishMachineFor (fun _ => True) work boundary
    (fun w _ d n => machine w d (n+2))
  return ⟨saved, .lexical left.lexical (same.symm ▸ right.lexical) empty⟩

end EsmSplit.Approaches.Operations.JointDecision

end
