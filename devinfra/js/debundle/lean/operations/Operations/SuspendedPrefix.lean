module

public import Operations.MachineExchange
public import Operations.MachinePrefix
public import Operations.MachineSchedule
public import EsmSplit.CoreJS.ExchangeScript

@[expose] public section

namespace EsmSplit.Approaches.Operations.SuspendExchange

open CoreJS CoreJS.LinkedBehavior

/-- A static exchange works as soon as inert rows can be skipped.
For reached reads, compare the post-states at the probe bound, then
use each prefix's exhaustion threshold at every requested budget. -/
def budgetPrefix (ready : State World.probe) (n : Nat) (us vs : List LinkedUnit)
    (plan : Option (List Nat) := ExchangeScript.scriptFor us vs) :
    Except String (PLift (∀ w d k, n+6 ≤ k ∨ n = 0 →
      Machine.runUnits (k+2) us (linkState w d ready) =
      Machine.runUnits (k+2) vs (linkState w d ready))) := do
  if let some ⟨direct⟩ := MachineExchange.checkStatic? us vs plan then
    return ⟨fun w d k _ => congrFun (direct w k) (linkState w d ready)⟩
  let some ⟨_, left⟩ := MachinePrefix.checkBudget? ready n us | throw "unsupported source prefix"
  let some ⟨_, right⟩ := MachinePrefix.checkBudget? ready n vs | throw "unsupported target prefix"
  let .isTrue empty := (inferInstance : Decidable (us.isEmpty = vs.isEmpty))
    | throw "different prefix exhaustion"
  let some ⟨same⟩ := MachineExchange.checkSchedule? us vs n (linkState World.probe [] ready) plan
    | throw "unsupported machine exchange"
  return ⟨by
    intro w d k bound
    have enough : n+6 ≤ n+6 ∨ n = 0 := .inl (Nat.le_refl _)
    rw [left World.probe [] (n+6) enough, right World.probe [] (n+6) enough] at same
    simp only [show ¬ n+6 < 2 by omega, false_and, ↓reduceIte] at same
    have transported := congrArg (linkState w d) (Res.ok.inj same).2
    rw [left w d k bound, right w d k bound, empty]
    split
    · rfl
    · exact congrArg (Res.ok ()) transported⟩

def uniformPrefix (ready : State World.probe) (n : Nat) (us vs : List LinkedUnit)
    (plan : Option (List Nat) := ExchangeScript.scriptFor us vs) :
    Except String (PLift (∀ m, n ≤ m → MachineFamily.EqualPrefix ready m us vs)) := do
  let ⟨same⟩ ← budgetPrefix ready n us vs plan
  return ⟨fun m ge w d => same w d (m+6) (.inl (Nat.add_le_add_right ge 6))⟩

def checkPrefix (ready : State World.probe) (n : Nat) (us vs : List LinkedUnit)
    (plan : Option (List Nat) := ExchangeScript.scriptFor us vs) :
    Except String (PLift (MachineFamily.EqualPrefix ready n us vs)) := do
  let ⟨same⟩ ← uniformPrefix ready n us vs plan
  return ⟨same n (Nat.le_refl n)⟩

end EsmSplit.Approaches.Operations.SuspendExchange

end
