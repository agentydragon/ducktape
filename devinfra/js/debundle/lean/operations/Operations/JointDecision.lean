module

public import Operations.StaticSegment
public import Operations.Schedule.Prepare
public import Operations.Machine.Compose
public import Operations.LinkedExchange

public section

namespace EsmSplit.Approaches.Operations.JointDecision

open CoreJS CoreJS.LinkedBehavior

/-- The only evidence accepted for an exact change of order. The domain
records whether any action actually needed the effective host promises. -/
abbrev Agreement (ps : List HostPromise) (work : MachineFamily.Prepared p q) :=
  (used : Bool) × PLift (MachineFamily.PrefixRuns (Compose.Domain ps used)
    work.pair.before.ready work.left work.right)

/-- A residual must be independent for arbitrary incoming states.
In particular an opaque operation can keep its position; it cannot
be passed over on the strength of its unchanged ID. -/
private def frame? (aligned : Bool) : ∀ xs ys,
    Option (PLift (∀ w n, (Machine.runUnits (n+2) xs : M w Unit) = Machine.runUnits (n+2) ys))
  | [], [] => some ⟨fun _ _ => rfl⟩
  | left, right => do
    guard aligned
    let ⟨frame⟩ ← MachineExchange.segment? left right
    return ⟨frame.machine⟩

/-- Compose from the shared state to the first opaque action. A frame
can close the remaining obligation uniformly. Otherwise each crossing
has to preserve behavior at its actual incoming state. -/
def derive (ps : List HostPromise) {pair : CheckedProbePair p q} (prepared : Schedule.Preparation pair) :
    Except ExactProjectedSwap.ExchangeRefusal (Agreement ps prepared.work.get) := do
  let work := prepared.work.get
  if let some row := prepared.changed.get then
    unless (prepared.plan.get.bind (DenseDecision.aligned? ps work)).isSome do
      throw { reason := s!"unit {row.id} changed its statement or captured bindings", units := [row.id] }
  let native := ps.contains .nativeArrayIteration &&
    MachineDenseSpread.closedSpread work.rows.before.units && MachineDenseSpread.closedSpread work.rows.after.units
  let ready := work.pair.before.ready
  if work.suffix.get.isOk && prepared.compact.get.isSome then
    if let some proof := Compose.compareAt? ps ready work.left work.right native 2
        (frame? prepared.changed.get.isNone) then
      return proof
  if let some row := prepared.changed.get then
    throw { reason := s!"unit {row.id} redirected a spread without an equal machine result", units := [row.id] }
  let ⟨runs⟩ ← MachineExchange.checkStepsFor (LinkedExchange.step? ready) work.left work.right prepared.plan.get
  return ⟨false, ⟨fun w _ d n => runs w n (linkState w d ready) ⟨d,rfl⟩⟩⟩

/-- One lift checks both full schedules, including exports, the first
machine transition and the entire suffix. The evidence, rather than
the selected operation, determines the required domain. -/
def exact? (ps : List HostPromise) {pair : CheckedProbePair p q} (prepared : Schedule.Preparation pair)
    (boundary : Thunk (Except ExactProjectedSwap.ExchangeRefusal
      (PLift (MachineFamily.Boundary prepared.work.get.pair)))) :
    Except ExactProjectedSwap.ExchangeRefusal (JointPlacement.Saved (fun _ => True) prepared.work.get ⊕
      JointPlacement.Saved (HostPromise.Worlds ps) prepared.work.get) := do
  let ⟨used,⟨runs⟩⟩ ← derive ps prepared
  let saved ← boundary.get
  let ⟨lift⟩ ← (MachineFamily.checkedLift prepared.work.get (some saved)).mapError fun reason => {reason}
  if h : used = true then
    return .inr ⟨saved.down, lift.lift (HostPromise.Worlds ps) fun w hw => runs w (fun _ => hw)⟩
  else
    return .inl ⟨saved.down, lift.lift (fun _ => True) fun w _ => runs w (fun required => (h required).elim)⟩

end EsmSplit.Approaches.Operations.JointDecision

end
