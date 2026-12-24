module

public import Checker.StaticSegment
public import Checker.Schedule.Prepare
public import Checker.Machine.Compose
public import Checker.LinkedExchange

public section

namespace Debundle.Checker.JointDecision

open CoreJS CoreJS.LinkedBehavior

/-- The only evidence accepted for an exact change of order. The domain
records whether any action actually needed the effective host promises. -/
abbrev Agreement (ps : List HostPromise) (work : MachineFamily.Prepared p q) :=
  (used : Bool) × PLift (MachineFamily.PrefixRuns (Domain ps used)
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

abbrev RunsFor (worlds : World → Prop) (s : State World.probe) (xs ys : List LinkedUnit) :=
  ∀ w, worlds w → ∀ d n, Machine.runUnits (n+2) xs (linkState w d s) =
    Machine.runUnits (n+2) ys (linkState w d s)

abbrev Runs (s : State World.probe) (xs ys : List LinkedUnit) :=
  ∀ w d n, Machine.runUnits (n+2) xs (linkState w d s) =
    Machine.runUnits (n+2) ys (linkState w d s)

/-- The judgment selects the local proof obligation. Neither consumer
chooses cuts, creates scripts or traverses the schedule independently. -/
structure Laws (ps : List HostPromise) (s : State World.probe) (R : List LinkedUnit → List LinkedUnit → Type) where
  lift : ∀ {xs ys}, Runs s xs ys → R xs ys
  trans : ∀ {xs ys zs}, R xs ys → R ys zs → R xs zs
  append : ∀ {xs ys}, R xs ys → ∀ tail, R (xs ++ tail) (ys ++ tail)
  pair : ∀ pre a b tail, Thunk (LinkedExchange.Checkpoint ps s pre) → Option (R (pre ++ a :: b :: tail) (pre ++ b :: a :: tail))

variable {ps : List HostPromise} {R : List LinkedUnit → List LinkedUnit → Type} {s : State World.probe}

private def join (laws : Laws ps s R) {pre a b xs ys} (h : R (pre ++ a) (pre ++ b))
    (k : R (pre ++ a ++ xs) (pre ++ a ++ ys)) : R (pre ++ (a ++ xs)) (pre ++ (b ++ ys)) := by
  rw [← List.append_assoc, ← List.append_assoc]
  exact laws.trans k (laws.append h ys)

/-- A barrier elsewhere in a permutation may prevent the region scan
from certifying the whole interval. Reuse it for an adjacent inversion
at the current cut when the ordinary pair rules are inconclusive. -/
private def regionPair? {ps s pre} (base : LinkedExchange.Checkpoint ps s pre) (a b : LinkedUnit) :
    Option (PLift (MachineExchange.PairAt (fun w t => ∃ d, t = linkState w d s) pre a b)) := do
  let slots ← Schedule.inventory? [a,b] [b,a]
  let path := MachineLiveBindings.analyze base.cut.facts none [a,b]
  let ⟨cert⟩ ← (MachineExchange.interval? [a,b] [b,a] base.cut.facts s.heap.size slots path).toOption
  return ⟨by
    intro w n initial start mid ran
    have facts := base.cut.valid w n initial start mid ran
    obtain ⟨d,rfl⟩ := start
    exact cert mid facts (MachineRegionExchange.prefixStore ran).1 n⟩

/-- Equal runs, and whether any step relied on a promise. -/
abbrev Exact (ps : List HostPromise) (s : State World.probe) (xs ys : List LinkedUnit) :=
  (used : Bool) × PLift (RunsFor (Domain ps used) s xs ys)

private def exactLaws (ps : List HostPromise) (s : State World.probe) : Laws ps s (Exact ps s) where
  lift h := ⟨false, ⟨fun w _ => h w⟩⟩
  trans a b := ⟨a.1 || b.1, ⟨fun w hw d n =>
    (a.2.down w (fun h => hw (by simp [h])) d n).trans (b.2.down w (fun h => hw (by simp [h])) d n)⟩⟩
  append a tail := ⟨a.1, ⟨by
    intro w hw d n
    rw [MachineExchange.append, MachineExchange.append, M.bind_apply, M.bind_apply, a.2.down w hw d n]⟩⟩
  pair pre a b tail base := do
    let ⟨used, ⟨swap⟩⟩ ← LinkedExchange.stepAt? base.get a b <|>
      (regionPair? base.get a b).map fun ⟨pair⟩ => ⟨false, ⟨fun w n s start => pair w n s start.2⟩⟩
    return ⟨used, ⟨by
      intro w hw d n
      apply MachineExchange.afterPrefix
      intro mid ran
      change Machine.runUnits _ ([a,b] ++ tail) mid = Machine.runUnits _ ([b,a] ++ tail) mid
      rw [MachineExchange.append, MachineExchange.append, M.bind_apply, M.bind_apply,
        swap w n _ ⟨hw,d,rfl⟩ mid ran]⟩⟩

private def remaining (xs ys : List LinkedUnit) (err : ExactProjectedSwap.ExchangeRefusal) :
    ExactProjectedSwap.ExchangeRefusal :=
  {err with exchange := err.exchange.map fun e =>
    ⟨e.pair, Thunk.mk fun _ => do
      let here ← e.untested.get
      let suffix ← Schedule.plan? xs ys
      let later ← ExchangeScript.requestedPairs (xs.map (·.id)) suffix.toList
      return here ++ later⟩}

open MachineLiveBindings

/-- Supplied words are consumed as written. Only the interval driver
chooses positions when there was no supplied word. -/
def replay (laws : Laws ps s R) (xs ys : List LinkedUnit) (steps : ExchangeScript.Plan) :=
  MachineExchange.foldPositions (R := R) (S := R)
    (fun ordered => laws.lift fun w d n => congrFun (ordered.runs w n) (linkState w d s))
    laws.trans (fun pre a b tail => laws.pair pre a b tail
      (Thunk.mk fun _ => LinkedExchange.checkpoint ps (linkedCut s pre))) xs ys steps

/-- Positions in a failed interval are local to it. Keep the common prefix
out of the permutation, and extend its facts only through the current
local rows preceding the requested exchange. -/
private def replayFrom (laws : Laws ps s R) {pre} (base : LinkedExchange.Checkpoint ps s pre)
    (xs ys : List LinkedUnit) (steps : ExchangeScript.Plan) :=
  -- The first local scope usually serves every shortened prefix of a rotation.
  -- ScopeIndex.of checks the actual bindings again at every row.
  let scope := xs.head?.map fun u => (ScopeIndex.of u.env.vars none).val
  MachineExchange.foldPositions (R := fun a b => R (pre ++ a) (pre ++ b))
    (S := fun a b => R (pre ++ a) (pre ++ b))
    (fun ordered => laws.lift fun w d n => MachineExchange.afterPrefix _ _ _ _ _
      fun mid _ => congrFun (ordered.runs w n) mid)
    laws.trans (fun localPre a b tail => by
      rw [← List.append_assoc, ← List.append_assoc]
      exact laws.pair (pre ++ localPre) a b tail (Thunk.mk fun _ =>
        base.extend localPre (finalFacts base.cut.facts scope localPre))) xs ys steps

/-- A failed coarse scan is not a verdict. Attach a conflict only when
the local proof fails on that very inversion. Opaque actions merely lack
a summary and do not establish a dependency. -/
def explain (scan : ScheduleFrontier.ScheduleIndex.Failure)
    (err : ExactProjectedSwap.ExchangeRefusal) : ExactProjectedSwap.ExchangeRefusal := Id.run do
  let .conflict _ hit := scan | return err
  let some stop := err.exchange | return err
  unless stop.pair == (hit.priorKey,hit.currentKey) do return err
  let dep : ExactProjectedSwap.Dependency ← match hit.hit.hazard with
    | .writeRead _ => pure .writeRead
    | .readWrite _ => pure .readWrite
    | .writeWrite _ => pure .writeWrite
    | .currentOpaque | .priorOpaque => return err
  let conflict : ExactProjectedSwap.BindingConflict := ⟨hit.priorKey,hit.currentKey,dep⟩
  return {err with reason := s!"{err.reason}: {conflict.reason}", bindingConflict := some conflict}

private def certify (laws : Laws ps s R) (index : Schedule.Inventory)
    (pre : Thunk (List LinkedUnit)) (a b : List LinkedUnit) (facts : Facts)
    (valid : ∀ w d n mid, Machine.runUnits (n+2) pre.get (linkState w d s) = .ok () mid → facts.Holds mid)
    (path : Analysis facts a) : Except ExactProjectedSwap.ExchangeRefusal (R (pre.get ++ a) (pre.get ++ b)) := do
  let cut : LinkedCut s pre.get := ⟨facts, by
    rintro w n _ ⟨d,rfl⟩ mid ran
    exact valid w d n mid ran⟩
  let base := Thunk.mk fun _ => LinkedExchange.checkpoint ps cut
  -- Fixed points need no concrete store. Inside a nontrivial closed
  -- interval, try to summarize all rows before constructing a swap word.
  if index.val.rank 0 != 1 && a.any (fun u => match u.stmt with
      | .expr (.assign (.member _ (.str (.text _))) _) => true
      | _ => false) then
    if let some reached := base.get.ordinary.get then
      if let .ok ⟨cert⟩ := MachineExchange.propertyInterval? a b reached.next index then
        return laws.lift fun w d n => MachineExchange.afterPrefix _ _ _ _ _ fun t h => by
          rw [reached.run (n+2) w trivial d] at h
          split at h
          · contradiction
          cases h
          exact cert w d n
  match MachineExchange.interval? a b facts s.heap.size index path with
  | .ok ⟨cert⟩ =>
    return laws.lift fun w d n => MachineExchange.afterPrefix _ _ _ _ _ fun t h =>
      cert t (valid w d n t h) (MachineRegionExchange.prefixStore h).1 n
  | .error failed =>
    (replayFrom laws base.get a b (index.plan 0)).mapError (explain failed)

private def intervals (laws : Laws ps s R) : List Nat → (pre : Thunk (List LinkedUnit)) →
    (xs ys : List LinkedUnit) → (facts : Facts) →
    (∀ w d n mid, Machine.runUnits (n+2) pre.get (linkState w d s) = .ok () mid → facts.Holds mid) →
    Except ExactProjectedSwap.ExchangeRefusal (R (pre.get ++ xs) (pre.get ++ ys))
  | [], _, xs, ys, _, _ => do
    if h : xs = [] ∧ ys = [] then return laws.lift (by rw [h.1,h.2]; exact fun _ _ _ => rfl)
    throw ("unmatched residual intervals" : ExactProjectedSwap.ExchangeRefusal)
  | k :: more, pre, xs, ys, facts, valid => do
    let a := xs.take k
    let b := ys.take k
    let some slots := Schedule.inventory? a b | throw ("invalid occurrence interval" : ExactProjectedSwap.ExchangeRefusal)
    let (path,first) ← (show Except ExactProjectedSwap.ExchangeRefusal
        (FinalFacts facts a × R (pre.get ++ a) (pre.get ++ b)) from do
      if slots.val.rank 0 == 1 then
        if let .ok ⟨ordered⟩ := MachineExchange.checkOrdered a b then
          return (finalFacts facts none a, laws.lift fun w d n =>
            MachineExchange.afterPrefix _ _ _ _ _ fun mid _ => congrFun (ordered.runs w n) mid)
      let path := analyze facts none a
      let proof ← (certify laws slots pre a b facts valid path).mapError (remaining (xs.drop k) (ys.drop k))
      return (path.toFinalFacts,proof))
    let rest ← intervals laws more (Thunk.mk fun _ => pre.get ++ a) (xs.drop k) (ys.drop k) path.final (by
      intro w d n t h
      change Machine.runUnits _ (pre.get ++ a) _ = _ at h
      rw [MachineExchange.append] at h
      obtain ⟨_,mid,ran,last⟩ := bind_ok h
      exact path.holds (valid w d n mid ran) last)
    return by simpa only [a,b,List.take_append_drop] using join laws first rest

def close (laws : Laws ps s R) (pre xs ys : List LinkedUnit) (slots : Schedule.Inventory) :
    Except ExactProjectedSwap.ExchangeRefusal (R (pre ++ xs) (pre ++ ys)) :=
  let path := finalFacts (Facts.linked s) none pre
  intervals laws (widths slots) (Thunk.mk fun _ => pre) xs ys path.final (fun _ d _ _ h =>
    path.holds (Facts.afterPrefix (pre := []) (fuel := 0) ⟨d,rfl⟩ rfl) h)

private def frame (ps : List HostPromise) (inventory : Schedule.Inventory) (changed : Option LinkedUnit)
    (s : State World.probe) (pre xs ys : List LinkedUnit) :
    Except ExactProjectedSwap.ExchangeRefusal (Exact ps s (pre ++ xs) (pre ++ ys)) := do
  if h : xs = [] ∧ ys = [] then
    return ⟨false, ⟨by rw [h.1,h.2]; exact fun _ _ _ _ => rfl⟩⟩
  if let some row := changed then
    throw { reason := s!"unit {row.id} redirected a spread without an equal machine result", units := [row.id] }
  let some slots := (if pre.isEmpty then some inventory else Schedule.inventory? xs ys)
    | throw ("invalid residual occurrences" : ExactProjectedSwap.ExchangeRefusal)
  close (exactLaws ps s) pre xs ys slots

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
  let s := work.pair.before.ready
  Compose.compareAt scanned 2 (frame ps inventory prepared.changed.get s) fun slots err =>
    -- A completed prefix can disagree before we visit any open interval.
    -- Scan its footprints once, using the inventory that located the pair.
    match MachineExchange.segment? scanned.left.done scanned.right.done (Facts.linked s) (some slots) with
    | .ok _ => err
    | .error failed => explain failed err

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

end Debundle.Checker.JointDecision

end
