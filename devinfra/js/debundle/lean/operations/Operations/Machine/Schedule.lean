module

public import Operations.Machine.Checkpoint
public import Operations.Machine.Prefix
public import Operations.Machine.Segments
public import Operations.Ordered.Execution
public import EsmSplit.CoreJS.ExchangeScript
public import EsmSplit.CoreJS.Host.HostPromise
public import EsmSplit.CoreJS.Equivalence.StateMatch

@[expose] public section

namespace EsmSplit.Approaches.Operations.SuspendExchange

/-- Explicit scripts are checked as supplied. For generated scripts the
    caller can share its delayed plan with the reached-state fallback. -/
inductive PrefixPlan where
  | generated (steps : Thunk (Option (List Nat)))
  | supplied (steps : Option (List Nat))

instance : Coe (Option (List Nat)) PrefixPlan := ⟨.supplied⟩

/-- Only a consumer checking the actual script needs its positions. -/
def PrefixPlan.materialize : PrefixPlan → Option (List Nat)
  | .generated steps => steps.get
  | .supplied steps => steps

end EsmSplit.Approaches.Operations.SuspendExchange

namespace EsmSplit.Approaches.Operations.MachineFamily

open CoreJS CoreJS.LinkedBehavior OrderedMachine

variable {p q : Program}

abbrev EqualPrefix (ready : State World.probe) (n : Nat) (us vs : List LinkedUnit) :=
  ∀ w d, Machine.runUnits (n+8) us (linkState w d ready) =
    Machine.runUnits (n+8) vs (linkState w d ready)

/-- One leftward insertion on the submitted rows. The source split and
target captures are shared by the literal and linked-read proofs. -/
structure Insertion (us vs : List LinkedUnit) where
  pre : List LinkedUnit
  rows : List LinkedUnit
  pivot : LinkedUnit
  tail : List LinkedUnit
  split : us = pre ++ (rows ++ pivot :: tail)
  ordered : MachineExchange.Ordered (pre ++ pivot :: (rows ++ tail)) vs

def insertion? (us vs : List LinkedUnit) (script : Option (List Nat)) :
    Option (Insertion us vs) := do
  let some (i :: steps) := script | none
  let start ← steps.foldlM (fun prev next => do
    guard (prev == next+1)
    return next) i
  let ⟨before, last, pivot, tail, cut⟩ ← ExchangeScript.position? us i
  let pre := before.take start
  let rows := before.drop start ++ [last]
  let ⟨ordered⟩ ← (MachineExchange.checkOrdered (pre ++ pivot :: (rows ++ tail)) vs).toOption
  return ⟨pre, rows, pivot, tail, by
    rw [cut]
    change before ++ last :: pivot :: tail = before.take start ++ ((before.drop start ++ [last]) ++ pivot :: tail)
    rw [List.append_assoc, ← List.append_assoc, List.take_append_drop]
    rfl, ordered⟩

/-- Extra units do not move the cut, but still rule out identical order. -/
structure Alignment where
  count : Nat
  sameLength : Bool

def Alignment.sameOrder (a : Alignment) : Bool := a.sameLength && a.count == 0

def alignment (us vs : List LinkedUnit) : Alignment :=
  go us vs 0 0
where
  go : List LinkedUnit → List LinkedUnit → Nat → Nat → Alignment
    | a :: as, b :: bs, i, cut => go as bs (i+1) (if a.id == b.id then cut else i+1)
    | us, vs, _, cut => ⟨cut, us.isEmpty && vs.isEmpty⟩

/-- The cut alone cannot select the ordered rule: a proper prefix of
the other schedule has no displacement but still has unmatched rows. -/
theorem alignment_sameOrder (us vs : List LinkedUnit) :
    (alignment us vs).sameOrder = true ↔ us.map LinkedUnit.id = vs.map LinkedUnit.id := by
  suffices scan : ∀ (as bs : List LinkedUnit) (i cut : Nat),
      (alignment.go as bs i cut).sameOrder = true ↔
        cut = 0 ∧ as.map LinkedUnit.id = bs.map LinkedUnit.id by
    simpa [alignment] using scan us vs 0 0
  intro as
  induction as with
  | nil => intro bs i cut; cases bs <;> simp [alignment.go, Alignment.sameOrder]
  | cons a as ih =>
    intro bs i cut
    cases bs with
    | nil => simp [alignment.go, Alignment.sameOrder]
    | cons b bs =>
      rw [alignment.go, ih]
      by_cases same : a.id = b.id <;> simp [same]

/-- The scan either keeps the previous cut or finds a displaced row
in the part of the prefix it just scanned. -/
private theorem scan_cut (us vs : List LinkedUnit) (i cut k : Nat)
    (hit : (alignment.go us vs i cut).count = k) :
    cut = k ∨ i < k ∧ (us.take (k-i)).map LinkedUnit.id ≠
      (vs.take (k-i)).map LinkedUnit.id := by
  induction us generalizing vs i cut with
  | nil => exact .inl hit
  | cons a us ih =>
    cases vs with
    | nil => exact .inl hit
    | cons b vs =>
      rw [alignment.go] at hit
      rcases ih vs (i+1) _ hit with last | ⟨later, changed⟩
      · split at last
        · exact .inl last
        · rename_i different
          right
          refine ⟨by omega, ?_⟩
          rw [show k-i = 1 by omega]
          simpa using different
      · right
        refine ⟨by omega, ?_⟩
        rw [show k-i = k-(i+1)+1 by omega]
        intro equal
        exact changed (List.cons.inj equal).2

theorem exchangeCount_changed (us vs : List LinkedUnit) {k : Nat}
    (hit : (alignment us vs).count = k) (positive : k ≠ 0) :
    (us.take k).map LinkedUnit.id ≠ (vs.take k).map LinkedUnit.id := by
  have changed := ((scan_cut us vs 0 0 k hit).resolve_left (Ne.symm positive)).2
  simpa using changed

/-- The reusable part of an exchange. The caller proves the prefix
either statically for every bound or just at the requested bound. -/
structure Schedule (pair : CheckedProbePair p q) (count : Nat) : Prop where
  ready : pair.before.ready = pair.after.ready
  root : pair.before.ready.region = 0
  changed : ((active pair.before).take count).map LinkedUnit.id ≠
    ((active pair.after).take count).map LinkedUnit.id
  tail : MachineExchange.Ordered ((active pair.before).drop count) ((active pair.after).drop count)

def schedule (pair : CheckedProbePair p q) (count : Nat)
    (rows : ScheduleRows pair)
    (initial : Option (PLift (pair.before.ready = pair.after.ready)) :=
      StateMatch.probe pair.before.ready pair.after.ready)
    (sameIds : Decidable ((rows.before.units.take count).map LinkedUnit.id =
      (rows.after.units.take count).map LinkedUnit.id) := inferInstance) :
    Except String (PLift (Schedule pair count)) := do
  let some ⟨ready⟩ := initial
    | throw "changed link state"
  let .isTrue root := (inferInstance : Decidable (pair.before.ready.region = 0))
    | throw "non-root region"
  let us := rows.before.units
  let vs := rows.after.units
  let .isFalse changed := sameIds
    | throw "expected an exchange"
  let ⟨tail⟩ ← MachineExchange.checkOrdered (us.drop count) (vs.drop count)
  return ⟨ready, root, by rwa [rows.before.active_eq, rows.after.active_eq],
    by rwa [rows.before.active_eq, rows.after.active_eq]⟩

/-- Keep the linked rows and the last displacement with a deferred suffix
check. Placement and startup may use different prefix rules, but neither
the suffix nor the initial heap comparison depends on the startup world. -/
structure Prepared (p q : Program) where
  pair : CheckedProbePair p q
  rows : ScheduleRows pair
  count : Nat
  initial : Option (PLift (pair.before.ready = pair.after.ready))
  suffix : Thunk (Except String (PLift (Schedule pair count)))
  sameOrder : Bool
  -- Several joint rules can miss before the machine tries the same rows.
  -- The pivot filter may need just the source prefix.
  leftSlice : Thunk {us // us = rows.before.units.take count}
  rightSlice : Thunk {vs // vs = rows.after.units.take count}

def prepare (pair : CheckedProbePair p q) (rows : ScheduleRows pair)
    (initial : Option (PLift (pair.before.ready = pair.after.ready)) :=
      StateMatch.probe pair.before.ready pair.after.ready) : Prepared p q :=
  let scan := alignment rows.before.units rows.after.units
  let count := scan.count
  -- The scan already witnessed the last displacement. Only a caller
  -- supplying an arbitrary cut needs to compare the prefix IDs again.
  ⟨pair, rows, count, initial, Thunk.mk fun _ => schedule pair count rows initial
    (if zero : count = 0 then .isTrue (by simp [zero])
     else .isFalse (exchangeCount_changed _ _ rfl zero)), scan.sameOrder,
    Thunk.mk fun _ => ⟨rows.before.units.take count, rfl⟩,
    Thunk.mk fun _ => ⟨rows.after.units.take count, rfl⟩⟩

def Prepared.left (work : Prepared p q) : List LinkedUnit := work.leftSlice.get.val
def Prepared.right (work : Prepared p q) : List LinkedUnit := work.rightSlice.get.val

theorem Prepared.left_active (work : Prepared p q) :
    work.left = (active work.pair.before).take work.count := by
  rw [work.rows.before.active_eq]
  exact work.leftSlice.get.property

theorem Prepared.right_active (work : Prepared p q) :
    work.right = (active work.pair.after).take work.count := by
  rw [work.rows.after.active_eq]
  exact work.rightSlice.get.property

/-- The checked suffix has the same IDs. Planning just the prepared
window gives exactly the whole active script, including refusal. -/
theorem Prepared.window_script (work : Prepared p q) (checked : Schedule work.pair work.count) :
    ExchangeScript.scriptFor work.left work.right =
      ExchangeScript.scriptFor work.rows.before.units work.rows.after.units := by
  rw [work.left_active, work.right_active, ← work.rows.before.active_eq, ← work.rows.after.active_eq]
  exact ExchangeScript.scriptFor_take work.count (sameUnit_ids checked.tail.same)

theorem Schedule.activeBefore {pair : CheckedProbePair p q} {count n : Nat}
    (c : Schedule pair count)
    (w : World) (d : Display)
    (exchanged : Machine.runUnits (n+2)
      ((active pair.before).take count) (linkState w d pair.before.ready) =
      Machine.runUnits (n+2) ((active pair.after).take count) (linkState w d pair.before.ready)) :
    beforeJobs w d (n+2) p = beforeJobs w d (n+2) q := by
  have initial : (linkState w d pair.before.ready).region = 0 := c.root
  simp only [beforeJobs, M.bind_apply, link_from_probe pair.before w d, link_from_probe pair.after w d,
    ← c.ready]
  rw [filter_inert n (unitsOf pair.before.linked) _ initial,
    filter_inert n (unitsOf pair.after.linked) _ initial]
  let us := active pair.before
  let vs := active pair.after
  change Machine.runUnits (n+2) us _ = Machine.runUnits (n+2) vs _
  rw [← List.take_append_drop count us, ← List.take_append_drop count vs,
    MachineExchange.append, MachineExchange.append, c.tail.runs w n,
    M.bind_apply, M.bind_apply, exchanged]

theorem Schedule.before {pair : CheckedProbePair p q} {count n : Nat}
    (c : Schedule pair count)
    (exchanged : EqualPrefix pair.before.ready n
      ((active pair.before).take count) ((active pair.after).take count)) (w : World) (d : Display) :
    beforeJobs w d (n+8) p = beforeJobs w d (n+8) q :=
  c.activeBefore (n := n+6) w d (exchanged w d)

/-- Below the cost of an inert row, compare the original schedules.
Only then can an exchange proof on the active prefixes take over. -/
theorem Schedule.beforeAllAt {pair : CheckedProbePair p q} {count : Nat}
    (c : Schedule pair count)
    (empty : (unitsOf pair.before.linked).isEmpty = (unitsOf pair.after.linked).isEmpty)
    (start : sameStart (unitsOf pair.before.linked) (unitsOf pair.after.linked) = true)
    (w : World) (d : Display)
    (exchanged : ∀ n,
      Machine.runUnits (n+2) ((active pair.before).take count) (linkState w d pair.before.ready) =
      Machine.runUnits (n+2) ((active pair.after).take count) (linkState w d pair.before.ready))
    (fuel : Nat) :
    beforeJobs w d fuel p = beforeJobs w d fuel q := by
  have higher := fun n => c.activeBefore (n := n) w d (exchanged n)
  simp only [beforeJobs, M.bind_apply, link_from_probe pair.before w d,
    link_from_probe pair.after w d, ← c.ready] at higher ⊢
  exact runUnits_from_two empty higher fuel (fun _ => start)

theorem Schedule.beforeAll {pair : CheckedProbePair p q} {count : Nat}
    (c : Schedule pair count)
    (empty : (unitsOf pair.before.linked).isEmpty = (unitsOf pair.after.linked).isEmpty)
    (start : sameStart (unitsOf pair.before.linked) (unitsOf pair.after.linked) = true)
    (exchanged : ∀ w d n,
      Machine.runUnits (n+2) ((active pair.before).take count) (linkState w d pair.before.ready) =
      Machine.runUnits (n+2) ((active pair.after).take count) (linkState w d pair.before.ready))
    (w : World) (d : Display) (fuel : Nat) :
    beforeJobs w d fuel p = beforeJobs w d fuel q := by
  exact c.beforeAllAt empty start w d (exchanged w d) fuel

structure Checked (p q : Program) : Type where
  sameExports : SameExports p q
  before : SameScheduleFrom 0 p q

theorem Checked.run (c : Checked p q) (w : World) (d : Display) (fuel : Nat) :
    Machine.runProgram w d fuel p = Machine.runProgram w d fuel q :=
  MachineCheckpoint.transfer (c.before w d fuel)

/-- Exact placement has already checked the public cells and both full
schedules. These facts say nothing about the one-tick transition. -/
structure Boundary (pair : CheckedProbePair p q) : Prop where
  exported : SameExports p q
  empty : (unitsOf pair.before.linked).isEmpty = (unitsOf pair.after.linked).isEmpty

/-- Check the suffix in both paths. Without placement evidence, preserve
the standalone order: public cells, suffix, then full-schedule emptiness. -/
def checkedSuffix (work : Prepared p q) (saved : Option (PLift (Boundary work.pair))) :
    Except String (PLift (Schedule work.pair work.count ∧ Boundary work.pair)) := do
  let pair := work.pair
  let rows := work.rows
  if let some ⟨boundary⟩ := saved then
    let ⟨checked⟩ ← work.suffix.get
    return ⟨checked, boundary⟩
  let .isTrue publicNames := (inferInstance : Decidable (exportsMatchFrom pair.before pair.after = true))
    | throw "changed public cells"
  let ⟨checked⟩ ← work.suffix.get
  let .isTrue empty := (inferInstance : Decidable (rows.before.full.isEmpty = rows.after.full.isEmpty))
    | throw "different empty schedules"
  return ⟨checked, pair.sameExports publicNames, by rwa [rows.before.all_eq, rows.after.all_eq]⟩

/-- The layout may rely on a deployment condition. Export identity is
unconditional; the job checkpoint requires evidence for this world. -/
structure CheckedFor (worlds : World → Prop) (p q : Program) : Prop where
  sameExports : SameExports p q
  before : ∀ w, worlds w → ∀ d fuel, beforeJobs w d fuel p = beforeJobs w d fuel q

abbrev PrefixRuns (worlds : World → Prop) (ready : State World.probe) (us vs : List LinkedUnit) :=
  ∀ w, worlds w → ∀ d n, Machine.runUnits (n+2) us (linkState w d ready) =
    Machine.runUnits (n+2) vs (linkState w d ready)

/-- A joint placement also uses the checked tail to extend its other
prefix proof. The machine lift preserves the prefix's world condition. -/
structure PrefixLift (work : Prepared p q) : Prop where
  schedule : Schedule work.pair work.count
  lift : ∀ worlds, PrefixRuns worlds work.pair.before.ready
    work.left work.right →
      CheckedFor worlds p q

def checkedLift (work : Prepared p q) (saved : Option (PLift (Boundary work.pair))) :
    Except String (PLift (PrefixLift work)) := do
  let rows := work.rows
  let evidence ← checkedSuffix work saved
  let checked := evidence.down.left
  let boundary := evidence.down.right
  let left := rows.before.full
  let right := rows.after.full
  let .isTrue start := (inferInstance : Decidable (sameStart left right = true))
    | throw "unsupported initial machine transition"
  return ⟨checked, fun _ runs =>
    ⟨boundary.exported, fun w hw d => checked.beforeAllAt boundary.empty
      (by rwa [rows.before.all_eq, rows.after.all_eq]) w d
      (by
        rw [← work.left_active, ← work.right_active]
        exact runs w hw d)⟩⟩

/-- Try several prefix rules on the same slices and checked boundary. -/
def checkWithFor {α : Type} (work : Prepared p q)
    (verify : ∀ us vs : List LinkedUnit,
      (∀ worlds, PrefixRuns worlds work.pair.before.ready us vs → CheckedFor worlds p q) →
        Except String α)
    (saved : Option (PLift (Boundary work.pair)) := none) :
    Except String α := do
  let ⟨proof⟩ ← checkedLift work saved
  verify work.left work.right proof.lift

def CheckedFor.unconditional (checked : CheckedFor (fun _ => True) p q) : Checked p q :=
  ⟨checked.sameExports, fun w => checked.before w trivial⟩

def checkWith (work : Prepared p q)
    (verify : ∀ us vs : List LinkedUnit, Except String (PLift (∀ w d n,
      Machine.runUnits (n+2) us (linkState w d work.pair.before.ready) =
      Machine.runUnits (n+2) vs (linkState w d work.pair.before.ready))))
    (saved : Option (PLift (Boundary work.pair)) := none) :
    Except String (Checked p q) := do
  checkWithFor work (saved := saved) fun us vs lift => do
    let ⟨runs⟩ ← verify us vs
    return (lift (fun _ => True) (fun w _ => runs w)).unconditional

/-- Only spreads need native iteration. The prefix check itself
validates each lexical read and allocation in the reached state. -/
def comparePrefix (work : Prepared p q) (ps : List HostPromise) (us vs : List LinkedUnit) :
    Except String (PLift (∀ w d n,
      Machine.runUnits (n+2) us (linkState w d work.pair.before.ready) =
      Machine.runUnits (n+2) vs (linkState w d work.pair.before.ready))) := do
  let rows := work.rows
  let nativeSpread := ps.contains .nativeArrayIteration &&
    MachineDenseSpread.closedSpread rows.before.units && MachineDenseSpread.closedSpread rows.after.units
  let some ⟨same⟩ := MachinePrefix.compare? work.pair.before.ready us vs nativeSpread
    | throw "incompatible machine prefix budgets"
  return ⟨fun w d n => same w d (n+2)⟩

def checkPair (work : Prepared p q) (ps : List HostPromise)
    (saved : Option (PLift (Boundary work.pair)) := none) :
    Except String (Checked p q) :=
  checkWith work (comparePrefix work ps) saved

end EsmSplit.Approaches.Operations.MachineFamily

end
