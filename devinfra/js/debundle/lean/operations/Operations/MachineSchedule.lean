module

public import Operations.MachineCheckpoint
public import Operations.MachineExchange
public import Operations.OrderedExecution
public import EsmSplit.CoreJS.StateMatch

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineFamily

open CoreJS CoreJS.LinkedBehavior OrderedMachine

variable {p q : Program}

abbrev EqualPrefix (ready : State World.probe) (n : Nat) (us vs : List LinkedUnit) :=
  ∀ w d, Machine.runUnits true (n+8) us (linkState w d ready) =
    Machine.runUnits true (n+8) vs (linkState w d ready)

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
    (rows : ScheduleRows pair := scheduleRows pair) :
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

theorem Schedule.before {pair : CheckedProbePair p q} {count n : Nat}
    (c : Schedule pair count)
    (exchanged : EqualPrefix pair.before.ready n
      ((active pair.before).take count) ((active pair.after).take count)) (w : World) (d : Display) :
    beforeJobs w d (n+8) p = beforeJobs w d (n+8) q := by
  have initial : (linkState w d pair.before.ready).region = 0 := c.root
  simp only [beforeJobs, M.bind_apply, link_from_probe pair.before w d, link_from_probe pair.after w d,
    ← c.ready]
  rw [filter_inert (n+6) (unitsOf pair.before.linked) _ initial,
    filter_inert (n+6) (unitsOf pair.after.linked) _ initial]
  let us := active pair.before
  let vs := active pair.after
  change Machine.runUnits true (n+8) us _ = Machine.runUnits true (n+8) vs _
  rw [← List.take_append_drop count us, ← List.take_append_drop count vs,
    MachineExchange.append, MachineExchange.append, c.tail.runs w n, M.bind_apply, M.bind_apply, exchanged w d]

end EsmSplit.Approaches.Operations.MachineFamily

end
