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

/-- Close exactly the remaining occurrences at their shared input.
A segment certifies all its crossings at once. Otherwise each crossing
must hold after the intermediate prefix, including its opaque actions. -/
private def frame (inventory : Schedule.Inventory) (changed : Option LinkedUnit) (s : State World.probe) (pre xs ys : List LinkedUnit) :
    Except ExactProjectedSwap.ExchangeRefusal (PLift (∀ w d n,
      Machine.runUnits (n+2) (pre ++ xs) (linkState w d s) = Machine.runUnits (n+2) (pre ++ ys) (linkState w d s))) := do
  if h : xs = [] ∧ ys = [] then
    return ⟨by rw [h.1,h.2]; exact fun _ _ _ => rfl⟩
  if let some row := changed then
    throw { reason := s!"unit {row.id} redirected a spread without an equal machine result", units := [row.id] }
  let positions := if pre.isEmpty then some inventory else Schedule.inventory? xs ys
  if let some ⟨cert⟩ := MachineExchange.segment? xs ys (MachineLiveBindings.Facts.linked s) positions then
    return ⟨by
      intro w d n
      apply MachineExchange.afterPrefix
      exact fun mid ran => cert.run mid (MachineLiveBindings.Facts.afterPrefix ⟨d,rfl⟩ ran) n⟩
  -- Positions come only from the residual. Keep the completed prefix
  -- in the premises: it can exclude low fuel or establish a live cell.
  let plan := (ExchangeScript.scriptFor xs ys).map (List.map (pre.length + ·))
  let ⟨runs⟩ ← MachineExchange.checkStepsFor (LinkedExchange.step? s) (pre ++ xs) (pre ++ ys) plan
  return ⟨fun w d n => runs w n (linkState w d s) ⟨d,rfl⟩⟩

/-- Check the inventory before composing the two linked orders. -/
def derive (ps : List HostPromise) {pair : CheckedProbePair p q} (prepared : Schedule.Preparation pair)
    (cuts : Thunk (Option (Compose.Cuts ps prepared.work.get.pair.before.ready
      prepared.work.get.left prepared.work.get.right))) :
    Except ExactProjectedSwap.ExchangeRefusal (Agreement ps prepared.work.get) := do
  let work := prepared.work.get
  if let some row := prepared.changed.get then
    unless (prepared.plan.get.bind (DenseDecision.aligned? ps work)).isSome do
      throw { reason := s!"unit {row.id} changed its statement or captured bindings", units := [row.id] }
  let some inventory := prepared.inventory.get | throw ("invalid linked occurrence inventory" : ExactProjectedSwap.ExchangeRefusal)
  let some scanned := cuts.get | throw ("unmatched pending occurrences" : ExactProjectedSwap.ExchangeRefusal)
  Compose.compareAt scanned 2 (frame inventory prepared.changed.get work.pair.before.ready)

/-- One lift checks both full schedules, including exports, the first
machine transition and the entire suffix. The evidence, rather than
the selected operation, determines the required domain. -/
def exact? (ps : List HostPromise) {pair : CheckedProbePair p q} (prepared : Schedule.Preparation pair)
    (cuts : Thunk (Option (Compose.Cuts ps prepared.work.get.pair.before.ready
      prepared.work.get.left prepared.work.get.right)))
    (boundary : Thunk (Except ExactProjectedSwap.ExchangeRefusal
      (PLift (MachineFamily.Boundary prepared.work.get.pair)))) :
    Except ExactProjectedSwap.ExchangeRefusal (JointPlacement.Saved (fun _ => True) prepared.work.get ⊕
      JointPlacement.Saved (HostPromise.Worlds ps) prepared.work.get) := do
  let ⟨used,⟨runs⟩⟩ ← derive ps prepared cuts
  let saved ← boundary.get
  let ⟨lift⟩ ← (MachineFamily.checkedLift prepared.work.get (some saved)).mapError fun reason => {reason}
  if h : used = true then
    return .inr ⟨saved.down, lift.lift (HostPromise.Worlds ps) fun w hw => runs w (fun _ => hw)⟩
  else
    return .inl ⟨saved.down, lift.lift (fun _ => True) fun w _ => runs w (fun required => (h required).elim)⟩

end EsmSplit.Approaches.Operations.JointDecision

end
