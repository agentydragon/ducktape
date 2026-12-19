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

/-- What the checker learned about the original prefixes. Keep the world
condition on the capture whose descriptor was resolved in that world. -/
inductive Prefix (work : MachineFamily.Prepared p q) : (World → Prop) → Prop where
  | segment (order : MachineExchange.Segment work.left work.right) : Prefix work (fun _ => True)
  | constant (rows : ConstantCallPlacement.Exchange work.pair.before.ready work.left work.right) :
      Prefix work (fun _ => True)
  | factory {ps : List HostPromise}
      (rows : MachineRegExp.FactorySwap ps work.pair.before.ready work.left work.right) :
      Prefix work (HostPromise.Worlds ps)
  | aggregates {last n cost}
      (left : DenseDecision.Trace work.pair.before.ready work.left last n cost)
      (right : DenseDecision.Trace work.pair.before.ready work.right last n cost) :
      Prefix work (fun _ => True)
  | arithmetic (rows : ArithmeticPlacement.Comparison work.pair.before.ready work.left work.right) :
      Prefix work (fun _ => True)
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
  | captureScript {ps : List HostPromise} (rows : MachineCapture.Script ps work.pair.before.ready work.left work.right) :
      Prefix work (HostPromise.Worlds ps)
  | append (rows : MachineStringAppendPlacement.Comparison work.pair.before.ready work.left work.right) :
      Prefix work (fun _ => True)
  | forwarded {next}
      (swapped : SameUnits work.left.reverse work.right)
      (left : ForwardedClosure.Pair work.pair.before.ready work.left next)
      (right : ForwardedClosure.Pair work.pair.before.ready work.right next) :
      Prefix work (fun _ => True)
  | lexical {next : State World.probe} {leftKnown rightKnown : List Addr}
      (left : MachinePrefix.Lexical work.pair.before.ready [] work.left next leftKnown)
      (right : MachinePrefix.Lexical work.pair.before.ready [] work.right next rightKnown)
      (empty : work.left.isEmpty = work.right.isEmpty) : Prefix work (fun _ => True)

/-- The machine lift and the prefix comparison name the same prepared cut. -/
structure Placement (worlds : World → Prop) (work : MachineFamily.Prepared p q) where
  saved : JointPlacement.Saved worlds work
  rows : Prefix work worlds

/-- Mixed plain records and arrays can cross several declarations. Require
the same linked units and compare both actual prefixes, including the two
fuel thresholds and the complete store. No spread or iterator is involved. -/
def aggregates? (work : MachineFamily.Prepared p q)
    (plan : Thunk (Option ExchangeScript.Plan))
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (Placement (fun _ => True) work) := do
  guard (work.left.any (fun u => u.stmt matches .decl .const _ (.arr _)) &&
    work.left.any (fun u => u.stmt matches .decl .const _ (.obj _)))
  let _ ← plan.get
  guard (unmatchedUnitIds work.left work.right).isEmpty
  let start := work.pair.before.ready
  let ⟨_, _, _, _, _, ⟨left⟩⟩ ← DenseDecision.plainTrace? start work.left
  let ⟨_, _, _, _, _, ⟨right⟩⟩ ← DenseDecision.plainTrace? start work.right
  let ⟨aligned, runs⟩ := (← DenseDecision.pairTraces? left right).down
  let saved ← JointPlacement.finishMachineFor (fun _ => True) work boundary
    (fun w _ d fuel => runs w d (fuel+2))
  return ⟨saved, .aggregates left aligned⟩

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

/-- A single exchange must be the last pair of the active cut. For a rotation
check the original declarations at each supplied position, in order. -/
def capture? (ps : List HostPromise) (work : MachineFamily.Prepared p q)
    (plan : Thunk (Option ExchangeScript.Plan))
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (Placement (HostPromise.Worlds ps) work) := do
  guard (!ps.isEmpty && work.left.length ≥ 2)
  let steps ← plan.get
  let cut := work.left.length - 2
  match steps.take 2 with
  | [_, _] =>
    -- Restrict this placement to rotations involving an admitted global read.
    guard (work.left.any fun u =>
      u.stmt matches .decl _ _ (.get (.prim (.globalRef _) []) (.str _)))
    let ⟨script⟩ ← MachineCapture.script? ps work.pair.before.ready work.left work.right steps.toList
    let saved ← JointPlacement.finishMachineFor (HostPromise.Worlds ps) work boundary script.machine
    return ⟨saved, .captureScript script⟩
  | [i] => guard (i == cut)
  | _ => none
  if cut == 0 then
    let (saved, ⟨read⟩) ← PropertyRead.check? ps work boundary
    return ⟨saved, .capture read.comparison⟩
  let ⟨prefixed⟩ ← MachineCapture.prefixed? ps work.pair.before.ready work.left work.right
  let saved ← JointPlacement.finishMachineFor (HostPromise.Worlds ps) work boundary prefixed.machine
  return ⟨saved, .prefixedCapture prefixed⟩

def append? (work : MachineFamily.Prepared p q) (plan : Thunk (Option (List Nat)))
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (Placement (fun _ => True) work) := do
  let comparison ← MachineStringAppendPlacement.check? work.pair.before.ready work.left work.right plan
  let saved ← JointPlacement.finishMachineFor (fun _ => True) work boundary
    (fun w _ d n => comparison.machine w d (n+2))
  return ⟨saved, .append comparison⟩

/-- Passing a closure through an identity function does not execute its body.
Compare the allocation and parameter cell as part of the complete post-state. -/
def forwarded? (work : MachineFamily.Prepared p q)
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (Placement (fun _ => True) work) := do
  match cut : work.left with
  | [a,b] =>
    let forwards := fun u : LinkedUnit => u.stmt matches .decl .const _ (.call (.var _) [.func _])
    guard (forwards a || forwards b)
    let ⟨ordered⟩ ← (MachineExchange.checkOrdered [b,a] work.right).toOption
    let l ← ForwardedClosure.check? work.pair.before.ready work.left
    let r ← ForwardedClosure.check? work.pair.before.ready work.right
    let ⟨same, machine⟩ ← MachinePrefix.compareBudgets? l.machine r.machine
    let saved ← JointPlacement.finishMachineFor (fun _ => True) work boundary
      (fun w _ d n => machine w trivial d (n+2))
    return ⟨saved, .forwarded (by simpa only [cut, List.reverse_cons, List.reverse_nil, List.nil_append, List.cons_append] using ordered.same) l.pair (same.symm ▸ r.pair)⟩
  | _ => none

/-- At zero ticks an empty schedule returns immediately; every nonempty one
exhausts before its first statement. The machine comparison already
distinguishes these cases. -/
private theorem sameEmpty {us vs : List LinkedUnit} {s : State w}
    (same : Machine.runUnits 0 us s = Machine.runUnits 0 vs s) : us.isEmpty = vs.isEmpty := by
  cases us with
  | nil =>
    cases vs with
    | nil => rfl
    | cons v vs => obtain ⟨_, _, _⟩ := v; cases (show Res.ok () s = .fuel from same)
  | cons u us =>
    cases vs with
    | nil => obtain ⟨_, _, _⟩ := u; cases (show Res.fuel = .ok () s from same)
    | cons => rfl

def lexical? (work : MachineFamily.Prepared p q)
    (boundary : Thunk (Option (PLift (MachineFamily.Boundary work.pair)))) :
    Option (Placement (fun _ => True) work) := do
  let left ← MachinePrefix.lexicalBudget? work.pair.before.ready work.left
  let right ← MachinePrefix.lexicalBudget? work.pair.before.ready work.right
  let ⟨same, machine⟩ ← MachinePrefix.compareBudgets? left.toPrefixBudget right.toPrefixBudget
  have empty := sameEmpty (machine World.probe trivial [] 0)
  let saved ← JointPlacement.finishMachineFor (fun _ => True) work boundary
    (fun w _ d n => machine w trivial d (n+2))
  return ⟨saved, .lexical left.lexical (same.symm ▸ right.lexical) empty⟩

end EsmSplit.Approaches.Operations.JointDecision

end
