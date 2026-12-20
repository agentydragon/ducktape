module

public import Operations.GuardedPlan
public import Operations.Arithmetic.Coverage

public section

namespace EsmSplit.Approaches.Operations.GuardedArithmetic

open CoreJS CoreJS.LinkedBehavior ScalarSchedule ArithmeticPlacement ArithmeticAdvance ScheduleFrontier

@[expose] def One (s t : Probe) (u : LinkedUnit) : Prop := ∃ b : Budget s [u], b.next = t

/-- One pass in source order. Store the consecutive budget equations in
the proof only; there is no target replay or table of pairs. -/
def collect (row : Nat → LinkedUnit) (s : Probe) (i : Nat) : (n : Nat) →
    Option (PLift (∃ before : Nat → Probe, before i = s ∧ ∀ j, i ≤ j → j < i+n →
      One (before j) (before (j+1)) (row j)))
  | 0 => some ⟨⟨fun _ => s, rfl, by intros; omega⟩⟩
  | n+1 => do
    let some b := ArithmeticPlacement.singleton? s (row i) | none
    let some ⟨rest⟩ := collect row b.next (i+1) n | none
    return ⟨by
      obtain ⟨before, start, steps⟩ := rest
      refine ⟨fun j => if j = i then s else before j, by simp, ?_⟩
      intro j lo hi
      change One (if j = i then s else before j) (if j+1 = i then s else before (j+1)) (row j)
      by_cases eq : j = i
      · subst j
        rw [ite_eq_left rfl, ite_eq_right (show i+1 ≠ i by omega)]
        exact ⟨b, start.symm⟩
      · rw [ite_eq_right eq, ite_eq_right (show j+1 ≠ i by omega)]
        exact steps j (by omega) (by omega)⟩

variable {p q : Program} {pair : CheckedProbePair p q}

abbrev effects (pair : CheckedProbePair p q) :=
  ArithmeticScan.effects (unitAt pair) (slots pair).sourceKeys.size

private theorem guards (x : ScheduleIndex) (row : Nat → LinkedUnit) (s : Probe)
    (ok : x.validate (ArithmeticScan.effects row x.sourceKeys.size) = true)
    (before : Nat → Probe) (start : before 0 = s)
    (steps : ∀ i, 0 ≤ i → i < 0 + x.sourceKeys.size →
      ∃ b : Budget (before i) [row i], b.next = before (i+1)) :
    Nonempty (ArithmeticPrefix.Guards (ArithmeticCuts.plan ok) row s) := by
  let plan := ArithmeticCuts.plan ok
  let n := x.sourceKeys.size
  have all (i) (hi : i < n) := steps i (Nat.zero_le i) (by simpa using hi)
  let budgets := fun i hi => (all i hi).choose
  let P := Invariant (traceOf before row) x.rank (ArithmeticScan.effects row n)
  have advance : ∀ i ∈ plan.source, ∀ E, SemanticCut.Enabled plan.edge E i →
      ArithmeticPrefix.Step P E i (row i) := by
    intro i hi E en
    exact sourceAdvance budgets (fun j hj => (all j hj).choose_spec)
      (List.mem_range.mp hi) (ArithmeticCoverage.cover row n before) en
  refine ⟨⟨P, ?_, advance, ?_⟩⟩
  · rw [← start]
    exact ArithmeticAdvance.initial (traceOf before row) _ _
  · apply ArithmeticExchange.forPlan (P := P) (row := row) (p := plan)
    · intro i hi E s en live
      obtain ⟨b,_⟩ := advance i hi E en s live
      exact ⟨b⟩
    · exact fun i _ acc hit => ArithmeticCoverage.cover row n before i acc hit

/-- Seed and advance the checked schedule. A caller using just a prefix
must separately project it and justify the common continuation. -/
def checkSlots (x : ScheduleIndex) (row : Nat → LinkedUnit) (s : Probe)
    (ok : x.validate (ArithmeticScan.effects row x.sourceKeys.size) = true) :
    Except String (PLift (Nonempty (ArithmeticPrefix.Guards (ArithmeticCuts.plan ok) row s))) := do
  let some ⟨trace⟩ := collect row s 0 x.sourceKeys.size | throw "missing source arithmetic budget"
  return ⟨by
    obtain ⟨before, start, steps⟩ := trace
    exact guards x row s ok before start steps⟩

structure Certificate (pair : CheckedProbePair p q) : Prop where
  order : GuardedPlan.Witness pair (effects pair)
  live : Nonempty (ArithmeticPrefix.Guards order.plan (unitAt pair) pair.before.ready)

private theorem assemble {x : ScheduleIndex} {lookup : Nat → LinkedUnit}
    (idx : x = slots pair) (same : lookup = unitAt pair)
    (h : GuardedPlan.Witness pair (ArithmeticScan.effects lookup x.sourceKeys.size))
    (ok : x.validate (ArithmeticScan.effects lookup x.sourceKeys.size) = true)
    (live : Nonempty (ArithmeticPrefix.Guards (ArithmeticCuts.plan ok) lookup pair.before.ready)) :
    Certificate pair := by
  subst x lookup
  exact ⟨h, live⟩

def check (pair : CheckedProbePair p q) : Except String (PLift (Certificate pair)) := do
  let prep ← ScalarSchedule.prepare pair
  let x := prep.index
  let lookup := prep.rows.lookup ∘ ScheduleIndex.slot x.sourceKeys
  let f := ArithmeticScan.effects lookup x.sourceKeys.size
  let ⟨h⟩ ← GuardedPlan.scan prep f
  have same : lookup = unitAt pair := by
    unfold lookup x
    rw [prep.rows.agrees, prep.exactIndex]
    rfl
  have ok : x.validate f = true := by
    rw [show x = slots pair from prep.exactIndex]
    exact h.ok
  let ⟨live⟩ ← checkSlots x lookup pair.before.ready ok
  return ⟨assemble prep.exactIndex same h ok live⟩

def Certificate.exactLayout (c : Certificate pair) (ps : List HostPromise) : FixedLayout.Exact ps p q :=
  c.order.exactLayout ps fun w _ d n => by
    obtain ⟨g⟩ := c.live
    exact ⟨g.machineCuts w d n⟩

theorem Certificate.checkpoint (c : Certificate pair) (w : World) (d : Display) (n : Nat) :
    beforeJobs w d n p = beforeJobs w d n q := by
  obtain ⟨g⟩ := c.live
  exact c.order.checkpoint w d n (g.machineCuts w d n)

end EsmSplit.Approaches.Operations.GuardedArithmetic

end
