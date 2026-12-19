module

public import Operations.CommonArithmetic
public import Operations.BarrierTail

public section

namespace EsmSplit.Approaches.Operations.CommonValidator

open CoreJS CoreJS.LinkedBehavior ScalarSchedule ArithmeticPlacement ArithmeticAdvance ScheduleFrontier SemanticCut

/-- Keep the full aligned index. Only the arithmetic prefix needs source
budgets; after it, all footprints are barriers and no pair can be enabled. -/
private theorem prefixCuts {p q} (pair : CheckedProbePair p q) (n : Nat)
    {lookup : Nat → LinkedUnit} (same : lookup = unitAt pair)
    (h : GuardedPlan.Witness pair (ArithmeticScan.effects lookup n))
    {before : Nat → Probe} (start : before 0 = pair.before.ready)
    (steps : ∀ i, 0 ≤ i → i < 0+n → GuardedArithmetic.One (before i) (before (i+1)) (lookup i)) : Cuts h := by
  subst lookup
  let row := unitAt pair
  let f := ArithmeticScan.effects row n
  let P := Invariant (traceOf before row) (slots pair).rank f
  have all (i) (hi : i < n) := steps i (Nat.zero_le i) (by simpa using hi)
  let budgets := fun i hi => (all i hi).choose
  have next (i) (hi : i < n) := (all i hi).choose_spec
  have advance (i) (hi : i < n) {E} (en : Enabled h.plan.edge E i) : ArithmeticPrefix.Step P E i (row i) :=
    sourceAdvance budgets next hi (ArithmeticCoverage.cover row n before) en
  have pairLaw (i j) (hi : i < n) (hj : j < n) (ind : Independent (f i) (f j))
      {E s} (ei : Enabled h.plan.edge E i) (ej : Enabled h.plan.edge E j) (live : P E s) :
      Comparison s [row i,row j] [row j,row i] := by
    obtain ⟨l,_⟩ := advance i hi ei s live
    obtain ⟨r,_⟩ := advance j hj ej s live
    obtain ⟨a,b,ha,hb,sep⟩ := ind
    exact ArithmeticExchange.comparison l r (ArithmeticCoverage.cover row n before i a ha)
      (ArithmeticCoverage.cover row n before j b hb) ⟨a,b,rfl,rfl,sep⟩
  have noEffect (i) (hi : n ≤ i) : h.plan.effect i = none := by
    change ArithmeticScan.effects row n i = none
    simp [ArithmeticScan.effects, Nat.not_lt.mpr hi]
  have edge (i j) (lt : i < j) (bad : ¬Independent (h.plan.effect i) (h.plan.effect j)) :
      h.plan.edge i j := ⟨lt,.inr bad⟩
  have seed : P (fun _ => False) pair.before.ready := start ▸ ArithmeticAdvance.initial _ _ _
  constructor
  · intro w d k
    refine ⟨BarrierTail.cuts n noEffect edge (fun E => ArithmeticPrefix.Reached P E w d)
      (ArithmeticPrefix.initial seed) ?_ ?_⟩
    · exact fun x hx _ _ _ en => ArithmeticPrefix.evalStep (advance x hx en)
    · rintro i j hi hj _ ind _ _ ei ej ⟨s, live, rfl⟩
      exact (pairLaw i j hi hj ind ei ej live).runs w d k
  · intro w d k
    refine ⟨BarrierTail.cuts n noEffect edge (fun E => ArithmeticPrefix.Reached P E w d)
      (ArithmeticPrefix.initial seed) ?_ ?_⟩
    · exact fun x hx _ _ _ en => ArithmeticPrefix.machineStep (advance x hx en)
    · rintro i j hi hj _ ind _ _ ei ej ⟨s, live, rfl⟩
      exact (pairLaw i j hi hj ind ei ej live).machine w d k

/-- Bound the prefix as for List.take: requesting all or more of the
source must check every slot without allocating beyond the source length. -/
def arithmeticPrefix {pair : CheckedProbePair p q} (prep : PreparedSlots pair) (n : Nat) : Summary pair :=
  if prep.index.sourceKeys.size ≤ n then arithmetic prep else
  let row := slotRow prep
  fromEffectTable (footprintTable row n) fun h => do
    let some ⟨trace⟩ := GuardedArithmetic.collect row pair.before.ready 0 n |
      throw "missing source arithmetic budget"
    return ⟨by
      obtain ⟨_, start, steps⟩ := trace
      exact prefixCuts pair n (slotRow_eq prep) h start steps⟩

end EsmSplit.Approaches.Operations.CommonValidator

end
