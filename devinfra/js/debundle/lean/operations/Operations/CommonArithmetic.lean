module

public import Operations.CommonValidator
public import Operations.GuardedArithmetic

public section

namespace EsmSplit.Approaches.Operations.CommonValidator

open CoreJS CoreJS.LinkedBehavior ScalarSchedule ScheduleFrontier

variable {p q : Program} {pair : CheckedProbePair p q}

/-- Dense slots are decoded through source occurrence IDs using the lookup
that was built and checked during alignment. -/
def slotRow (prep : PreparedSlots pair) :=
  prep.rows.lookup ∘ ScheduleIndex.slot prep.index.sourceKeys

theorem slotRow_eq (prep : PreparedSlots pair) : slotRow prep = unitAt pair := by
  rw [slotRow, prep.rows.agrees, prep.exactIndex]
  rfl

private theorem fullCuts {x : ScheduleIndex} {row : Nat → LinkedUnit}
    (idx : x = slots pair) (same : row = unitAt pair)
    (h : GuardedPlan.Witness pair (ArithmeticScan.effects row x.sourceKeys.size))
    {ok : x.validate (ArithmeticScan.effects row x.sourceKeys.size) = true}
    (live : Nonempty (ArithmeticPrefix.Guards (ArithmeticCuts.plan ok) row pair.before.ready)) : Cuts h := by
  subst x row
  obtain ⟨g⟩ := live
  exact ⟨fun w d n => ⟨g.evalCuts w d n⟩, fun w d n => ⟨g.machineCuts w d n⟩⟩

/-- Pass the built array across a call boundary before installing the accessor.
In the 128-peer Callgrind fixture, capturing the table builder instead
rebuilt it 129 times for a full schedule and 130 with a trailing throw.
Both cases build once here. This measures the fixture, not total complexity.
The proof continuation receives precisely the plan for this table. -/
@[noinline] def fromEffectTable (table : Array Effect)
    (finish : (h : GuardedPlan.Witness pair (fun i => (table[i]?).join)) →
      Except String (PLift (Cuts h))) : Summary pair :=
  ⟨fun i => (table[i]?).join, finish⟩

@[expose] def footprintTable (row : Nat → LinkedUnit) (n : Nat) : Array Effect :=
  Array.ofFn (fun i : Fin n => ArithmeticScan.footprint (row i.val))

def arithmetic (prep : PreparedSlots pair) : Summary pair :=
  fromEffectTable (footprintTable (slotRow prep) prep.index.sourceKeys.size) fun h => do
    have hw : GuardedPlan.Witness pair (ArithmeticScan.effects (slotRow prep) prep.index.sourceKeys.size) := h
    let ⟨live⟩ ← GuardedArithmetic.checkSlots prep.index (slotRow prep) pair.before.ready
      (by rw [show prep.index = slots pair from prep.exactIndex];
          simpa only [prep.exactIndex] using hw.ok)
    return ⟨fullCuts prep.exactIndex (slotRow_eq prep) hw live⟩

end EsmSplit.Approaches.Operations.CommonValidator

end
