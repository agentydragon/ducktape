module

public import Operations.MachineCheckpoint
public import Operations.MachineExchange
public import Operations.MachinePrefix
public import Operations.OrderedExecution
public import EsmSplit.CoreJS.HostPromise
public import EsmSplit.CoreJS.StateMatch

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineFamily

open CoreJS CoreJS.LinkedBehavior OrderedMachine

variable {p q : Program}

abbrev EqualPrefix (ready : State World.probe) (n : Nat) (us vs : List LinkedUnit) :=
  ∀ w d, Machine.runUnits (n+8) us (linkState w d ready) =
    Machine.runUnits (n+8) vs (linkState w d ready)

/-- Cut after the last displaced executable unit. Unmatched units are
still checked by the suffix proof. -/
def exchangeCount (us vs : List LinkedUnit) : Nat :=
  go us vs 0 0
where
  go : List LinkedUnit → List LinkedUnit → Nat → Nat → Nat
    | a :: as, b :: bs, i, cut => go as bs (i+1) (if a.id == b.id then cut else i+1)
    | _, _, _, cut => cut

/-- The reusable part of an exchange. The caller proves the prefix
either statically for every bound or just at the requested bound. -/
structure Schedule (pair : CheckedProbePair p q) (count : Nat) : Prop where
  ready : pair.before.ready = pair.after.ready
  root : pair.before.ready.region = 0
  changed : ((active pair.before).take count).map LinkedUnit.id ≠
    ((active pair.after).take count).map LinkedUnit.id
  tail : MachineExchange.Ordered ((active pair.before).drop count) ((active pair.after).drop count)

def schedule (pair : CheckedProbePair p q) (count : Nat)
    (rows : ScheduleRows pair) :
    Except String (PLift (Schedule pair count)) := do
  let some ⟨ready⟩ := StateMatch.probe pair.before.ready pair.after.ready
    | throw "changed link state"
  let .isTrue root := (inferInstance : Decidable (pair.before.ready.region = 0))
    | throw "non-root region"
  let us := rows.before.units
  let vs := rows.after.units
  let .isFalse changed := (inferInstance : Decidable
      ((us.take count).map LinkedUnit.id = (vs.take count).map LinkedUnit.id))
    | throw "expected an exchange"
  let ⟨tail⟩ ← MachineExchange.checkOrdered (us.drop count) (vs.drop count)
  return ⟨ready, root, by rwa [rows.before.active_eq, rows.after.active_eq],
    by rwa [rows.before.active_eq, rows.after.active_eq]⟩

theorem Schedule.activeBefore {pair : CheckedProbePair p q} {count n : Nat}
    (c : Schedule pair count)
    (exchanged : ∀ w d, Machine.runUnits (n+2)
      ((active pair.before).take count) (linkState w d pair.before.ready) =
      Machine.runUnits (n+2) ((active pair.after).take count) (linkState w d pair.before.ready)) (w : World) (d : Display) :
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
    MachineExchange.append, MachineExchange.append, OrderedMachine.runTwo (w := w) c.tail.same c.tail.scopes n,
    M.bind_apply, M.bind_apply, exchanged w d]

theorem Schedule.before {pair : CheckedProbePair p q} {count n : Nat}
    (c : Schedule pair count)
    (exchanged : EqualPrefix pair.before.ready n
      ((active pair.before).take count) ((active pair.after).take count)) (w : World) (d : Display) :
    beforeJobs w d (n+8) p = beforeJobs w d (n+8) q :=
  c.activeBefore (n := n+6) exchanged w d

/-- Below the cost of an inert row, compare the original schedules.
Only then can an exchange proof on the active prefixes take over. -/
theorem Schedule.beforeAll {pair : CheckedProbePair p q} {count : Nat}
    (c : Schedule pair count)
    (empty : (unitsOf pair.before.linked).isEmpty = (unitsOf pair.after.linked).isEmpty)
    (start : sameStart (unitsOf pair.before.linked) (unitsOf pair.after.linked) = true)
    (exchanged : ∀ w d n,
      Machine.runUnits (n+2) ((active pair.before).take count) (linkState w d pair.before.ready) =
      Machine.runUnits (n+2) ((active pair.after).take count) (linkState w d pair.before.ready))
    (w : World) (d : Display) (fuel : Nat) :
    beforeJobs w d fuel p = beforeJobs w d fuel q := by
  by_cases small : fuel < 2
  · simp only [beforeJobs, M.bind_apply, link_from_probe pair.before w d,
      link_from_probe pair.after w d, ← c.ready]
    exact runUnits_small fuel small empty (fun _ => start) _
  · obtain ⟨n, rfl⟩ : ∃ n, fuel = n + 2 := ⟨fuel-2, by omega⟩
    exact c.activeBefore (fun w d => exchanged w d n) w d

structure Checked (p q : Program) : Type where
  sameExports : SameExports p q
  before : SameScheduleFrom 0 p q

theorem Checked.run (c : Checked p q) (w : World) (d : Display) (fuel : Nat) :
    Machine.runProgram w d fuel p = Machine.runProgram w d fuel q :=
  MachineCheckpoint.transfer (c.before w d fuel)

/-- Only the displaced prefix needs a specialized proof. Check the link,
original first tick and ordered suffix once for either prefix rule. -/
def checkWith (pair : CheckedProbePair p q) (rows : ScheduleRows pair)
    (verify : ∀ us vs : List LinkedUnit, Except String (PLift (∀ w d n,
      Machine.runUnits (n+2) us (linkState w d pair.before.ready) =
      Machine.runUnits (n+2) vs (linkState w d pair.before.ready)))) :
    Except String (Checked p q) := do
  let .isTrue publicNames := (inferInstance : Decidable (exportsMatchFrom pair.before pair.after = true))
    | throw "changed public cells"
  let count := exchangeCount rows.before.units rows.after.units
  let ⟨checked⟩ ← schedule pair count rows
  let left := rows.before.full
  let right := rows.after.full
  let .isTrue empty := (inferInstance : Decidable (left.isEmpty = right.isEmpty))
    | throw "different empty schedules"
  let .isTrue start := (inferInstance : Decidable (sameStart left right = true))
    | throw "unsupported initial machine transition"
  let ⟨runs⟩ ← verify (rows.before.units.take count) (rows.after.units.take count)
  return ⟨pair.sameExports publicNames, checked.beforeAll
    (by rwa [rows.before.all_eq, rows.after.all_eq])
    (by rwa [rows.before.all_eq, rows.after.all_eq])
    (by rwa [rows.before.active_eq, rows.after.active_eq])⟩

/-- Scalar placement needs no host promise. Array placement is restricted
to closed spread schedules with native iteration on both sides. The budget
proof still checks the live descriptors at each spread. -/
def checkPair (pair : CheckedProbePair p q) (rows : ScheduleRows pair) (ps : List HostPromise) :
    Except String (Checked p q) :=
  checkWith pair rows fun us vs => do
    let scalar := fun (u : LinkedUnit) => match u.stmt with
      | .decl kind _ e => kind != .var && e.literalValue?.isSome
      | .expr (.str _) | .expr (.num _) => true
      | _ => false
    unless (us.all scalar && vs.all scalar) ||
        (ps.contains .nativeArrayIteration && MachineDenseSpread.closedSpread rows.before.units &&
          MachineDenseSpread.closedSpread rows.after.units) do
      throw "expected scalar initializers or a closed native array spread"
    let some ⟨same⟩ := MachinePrefix.compare? pair.before.ready us vs
      | throw "incompatible machine prefix budgets"
    return ⟨fun w d n => same w d (n+2)⟩

end EsmSplit.Approaches.Operations.MachineFamily

end
