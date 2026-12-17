module

public import Operations.StaticSegment
public import Operations.MachinePrefix
public import Operations.MachineSchedule
public import EsmSplit.CoreJS.ExchangeScript

@[expose] public section

namespace EsmSplit.Approaches.Operations.SuspendExchange

open CoreJS CoreJS.LinkedBehavior

abbrev ProbeExchange (ready : State World.probe) (n : Nat) (us vs : List LinkedUnit) :=
  Machine.runUnits (n+8) us (linkState World.probe [] ready) =
    Machine.runUnits (n+8) vs (linkState World.probe [] ready)

/-- A single nonstatic swap has only one reached prefix. Save that cut
while checking the source. Longer scripts may change the prefix between
swaps, so the general checker still follows their intermediate schedules. -/
def budgetedSource? (ready : State World.probe) (n : Nat) (us vs : List LinkedUnit) (plan : Option (List Nat)) :
    Option (MachinePrefix.ExchangeBudget ready us n × Thunk (Option (PLift (ProbeExchange ready n us vs)))) := do
  if let some [i] := plan then
    if let some ⟨pre, a, b, tail, cut⟩ := ExchangeScript.position? us i then
      let (all, point) ← MachinePrefix.captureBudget? n ready pre (a :: b :: tail)
      return (cut ▸ all, Thunk.mk fun _ => do
        have reached : Machine.runUnits (n+8) pre (linkState World.probe [] ready) =
            .ok () (linkState World.probe [] point.val) := by
          simpa only [show ¬n+6 < 2 by omega, false_and, ↓reduceIte] using
            point.2 World.probe [] (n+6) (.inl (Nat.le_refl _))
        let ⟨swap⟩ ← MachineExchange.checkAtReached? .empty none n _ pre a b tail _ reached
        let ⟨ordered⟩ ← (MachineExchange.checkOrdered (pre ++ b :: a :: tail) vs).toOption
        return ⟨by
          change Machine.runUnits (n+8) us _ = _
          rw [cut]
          exact swap.trans (congrFun (ordered.runs World.probe (n+6)) _)⟩)
  let all ← MachinePrefix.checkBudget? ready n us
  return (all, Thunk.mk fun _ => MachineExchange.checkSchedule? us vs n (linkState World.probe [] ready) plan)

/-- Explicit scripts are checked as supplied. For generated scripts the
    caller can share its delayed plan with the reached-state fallback. -/
inductive PrefixPlan where
  | generated (steps : Thunk (Option (List Nat)))
  | supplied (steps : Option (List Nat))

instance : Coe (Option (List Nat)) PrefixPlan := ⟨.supplied⟩

/-- A static exchange works as soon as inert rows can be skipped.
For reached reads, compare the post-states at the probe bound, then
use each prefix's exhaustion threshold at every requested budget. -/
def budgetPrefix (ready : State World.probe) (n : Nat) (us vs : List LinkedUnit)
    (plan : PrefixPlan := .generated (Thunk.mk fun _ => ExchangeScript.scriptFor us vs)) :
    Except String (PLift (∀ w d k, n+6 ≤ k ∨ n = 0 →
      Machine.runUnits (k+2) us (linkState w d ready) =
      Machine.runUnits (k+2) vs (linkState w d ready))) := do
  let direct := match plan with
    | .generated _ => MachineExchange.checkSegments? us vs
    | .supplied steps => MachineExchange.checkStatic? us vs steps
  if let some ⟨direct⟩ := direct then
    return ⟨fun w d k _ => congrFun (direct w k) (linkState w d ready)⟩
  let steps := match plan with
    | .generated lazySteps => lazySteps.get
    | .supplied steps => steps
  let some (⟨_, left⟩, replay) := budgetedSource? ready n us vs steps | throw "unsupported source prefix"
  let some ⟨_, right⟩ := MachinePrefix.checkBudget? ready n vs | throw "unsupported target prefix"
  let .isTrue empty := (inferInstance : Decidable (us.isEmpty = vs.isEmpty))
    | throw "different prefix exhaustion"
  let some ⟨same⟩ := replay.get
    | throw "unsupported machine exchange"
  return ⟨by
    intro w d k bound
    have enough : n+6 ≤ n+6 ∨ n = 0 := .inl (Nat.le_refl _)
    unfold ProbeExchange at same
    rw [left World.probe [] (n+6) enough, right World.probe [] (n+6) enough] at same
    simp only [show ¬ n+6 < 2 by omega, false_and, ↓reduceIte] at same
    have transported := congrArg (linkState w d) (Res.ok.inj same).2
    rw [left w d k bound, right w d k bound, empty]
    split
    · rfl
    · exact congrArg (Res.ok ()) transported⟩

def uniformPrefix (ready : State World.probe) (n : Nat) (us vs : List LinkedUnit)
    (plan : PrefixPlan := .generated (Thunk.mk fun _ => ExchangeScript.scriptFor us vs)) :
    Except String (PLift (∀ m, n ≤ m → MachineFamily.EqualPrefix ready m us vs)) := do
  let ⟨same⟩ ← budgetPrefix ready n us vs plan
  return ⟨fun m ge w d => same w d (m+6) (.inl (Nat.add_le_add_right ge 6))⟩

def checkPrefix (ready : State World.probe) (n : Nat) (us vs : List LinkedUnit)
    (plan : PrefixPlan := .generated (Thunk.mk fun _ => ExchangeScript.scriptFor us vs)) :
    Except String (PLift (MachineFamily.EqualPrefix ready n us vs)) := do
  let ⟨same⟩ ← uniformPrefix ready n us vs plan
  return ⟨same n (Nat.le_refl n)⟩

end EsmSplit.Approaches.Operations.SuspendExchange

end
