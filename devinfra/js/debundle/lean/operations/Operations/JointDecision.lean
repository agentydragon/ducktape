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

/-- Widths of the irreducible intervals of the requested permutation.
Accumulate successive fixed points together, even at an opaque cut. -/
private def widths (slots : Schedule.Inventory) : List Nat := Id.run do
  let mut out := #[]
  let mut hi := 0
  let mut lo := 0
  let mut fixed := 0
  for i in [:slots.val.forward.size] do
    hi := max hi (slots.val.rank i)
    if hi == i+1 then
      if lo == i then fixed := fixed + 1
      else
        if fixed > 0 then out := out.push fixed
        fixed := 0
        out := out.push (hi - lo)
      lo := hi
  if fixed > 0 then out := out.push fixed
  return out.toList

private abbrev Part (s : State World.probe) (pre xs ys : List LinkedUnit) :=
  ∀ w d n, Machine.runUnits (n+2) (pre ++ xs) (linkState w d s) =
    Machine.runUnits (n+2) (pre ++ ys) (linkState w d s)

private theorem join {s pre a b xs ys} (h : Part s pre a b) (k : Part s (pre ++ a) xs ys) :
    Part s pre (a ++ xs) (b ++ ys) := by
  intro w d n
  rw [← List.append_assoc, ← List.append_assoc, k w d n, MachineExchange.append _ (pre ++ a),
    MachineExchange.append _ (pre ++ b), M.bind_apply, M.bind_apply, h w d n]

private def remaining (xs ys : List LinkedUnit) (err : ExactProjectedSwap.ExchangeRefusal) :
    ExactProjectedSwap.ExchangeRefusal :=
  {err with exchange := err.exchange.map fun e =>
    ⟨e.pair, Thunk.mk fun _ => do
      let here ← e.untested.get
      let suffix ← ExchangeScript.scriptFor xs ys
      let later ← ExchangeScript.requestedPairs (xs.map (·.id)) suffix
      return here ++ later⟩}

open MachineLiveBindings

private def certify (s : State World.probe) (index : Schedule.Inventory)
    (pre : Thunk (List LinkedUnit)) (a b : List LinkedUnit) (facts : Facts)
    (valid : ∀ w d n mid, Machine.runUnits (n+2) pre.get (linkState w d s) = .ok () mid → facts.Holds mid)
    (path : Analysis facts a) : Except ExactProjectedSwap.ExchangeRefusal (PLift (Part s pre.get a b)) := do
  if let some ⟨cert⟩ := MachineExchange.segment? a b facts (some index) path then
    return ⟨fun w d n => MachineExchange.afterPrefix _ _ _ _ _ fun t h => cert.run t (valid w d n t h) n⟩
  let positions := (ExchangeScript.scriptFor a b).map (List.map (pre.get.length + ·))
  let ⟨runs⟩ ← MachineExchange.checkStepsFor (LinkedExchange.step? s) (pre.get ++ a) (pre.get ++ b) positions
  return ⟨fun w d n => runs w n (linkState w d s) ⟨d,rfl⟩⟩

private def intervals (s : State World.probe) : List Nat → (pre : Thunk (List LinkedUnit)) →
    (xs ys : List LinkedUnit) → (facts : Facts) →
    (∀ w d n mid, Machine.runUnits (n+2) pre.get (linkState w d s) = .ok () mid → facts.Holds mid) →
    Except ExactProjectedSwap.ExchangeRefusal (PLift (Part s pre.get xs ys))
  | [], _, xs, ys, _, _ => do
    if h : xs = [] ∧ ys = [] then return ⟨by rw [h.1,h.2]; exact fun _ _ _ => rfl⟩
    throw ("unmatched residual intervals" : ExactProjectedSwap.ExchangeRefusal)
  | k :: more, pre, xs, ys, facts, valid => do
    let a := xs.take k
    let b := ys.take k
    let path := analyze facts none a
    let some slots := Schedule.inventory? a b | throw ("invalid occurrence interval" : ExactProjectedSwap.ExchangeRefusal)
    let ⟨first⟩ ← (certify s slots pre a b facts valid path).mapError (remaining (xs.drop k) (ys.drop k))
    let ⟨rest⟩ ← intervals s more (Thunk.mk fun _ => pre.get ++ a) (xs.drop k) (ys.drop k) path.final (by
      intro w d n t h
      change Machine.runUnits _ (pre.get ++ a) _ = _ at h
      rw [MachineExchange.append] at h
      obtain ⟨_,mid,ran,last⟩ := bind_ok h
      exact path.holds (valid w d n mid ran) last)
    return ⟨by simpa only [a,b,List.take_append_drop] using join first rest⟩

private def frame (inventory : Schedule.Inventory) (changed : Option LinkedUnit)
    (s : State World.probe) (pre xs ys : List LinkedUnit) :
    Except ExactProjectedSwap.ExchangeRefusal (PLift (Part s pre xs ys)) := do
  if h : xs = [] ∧ ys = [] then
    return ⟨by rw [h.1,h.2]; exact fun _ _ _ => rfl⟩
  if let some row := changed then
    throw { reason := s!"unit {row.id} redirected a spread without an equal machine result", units := [row.id] }
  let some slots := (if pre.isEmpty then some inventory else Schedule.inventory? xs ys)
    | throw ("invalid residual occurrences" : ExactProjectedSwap.ExchangeRefusal)
  let path := analyze (Facts.linked s) none pre
  intervals s (widths slots) (Thunk.mk fun _ => pre) xs ys path.final (fun _ d _ _ h =>
    path.holds (Facts.afterPrefix (pre := []) (fuel := 0) ⟨d,rfl⟩ rfl) h)

/-- Check the inventory before composing the two linked orders. -/
def derive (ps : List HostPromise) {pair : CheckedProbePair p q} (prepared : Schedule.Preparation pair)
    (cuts : Thunk (Option (Compose.Cuts ps prepared.work.get.pair.before.ready
      prepared.work.get.left prepared.work.get.right))) :
    Except ExactProjectedSwap.ExchangeRefusal (Agreement ps prepared.work.get) := do
  let work := prepared.work.get
  let some inventory := prepared.inventory.get | throw ("invalid linked occurrence inventory" : ExactProjectedSwap.ExchangeRefusal)
  if let some row := prepared.changed.get then
    unless (DenseDecision.aligned? ps work inventory.single?).isSome do
      throw { reason := s!"unit {row.id} changed its statement or captured bindings", units := [row.id] }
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
