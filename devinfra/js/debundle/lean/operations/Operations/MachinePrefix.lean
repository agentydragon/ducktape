module

public import Operations.MachineDeclaration
public import Operations.MachineDenseSpread
public import EsmSplit.CoreJS.StateMatch

public section

namespace EsmSplit.Approaches.Operations.MachinePrefix

open CoreJS CoreJS.LinkedBehavior

/-- Each statement starts with the same fuel. The first short statement
exhausts the prefix; otherwise the next statement sees its post-state. -/
structure PrefixBudget (s : State World.probe) (us : List LinkedUnit) where
  threshold : Nat
  next : State World.probe
  run : ∀ fuel w d, Machine.runUnits fuel us (linkState w d s) =
    if fuel < threshold then .fuel else .ok () (linkState w d next)

def prefixBudget? (s : State World.probe) (us : List LinkedUnit) (nativeSpread := true) :
    Option (PrefixBudget s us) :=
  match us with
  | [] => some ⟨0, s, by intro fuel w d; rw [ite_eq_right (Nat.not_lt_zero fuel)]; rfl⟩
  | u :: us => do
    let literalArray := match u.stmt with
      | .decl .const _ (.arr es) => es.all fun e => e.literalValue?.isSome
      | _ => false
    let first ← MachineDeclaration.scalar? s u <|> MachineDeclaration.emptyObject? s u <|>
      (if nativeSpread || literalArray then MachineDenseSpread.arrayBudget? s u else none)
    let rest ← prefixBudget? first.next us nativeSpread
    return ⟨max first.threshold rest.threshold, rest.next, by
      intro fuel w d
      rw [Machine.runUnits, M.bind_apply, first.run fuel w trivial]
      by_cases h : fuel < first.threshold
      · rw [ite_eq_left h, ite_eq_left (show fuel < max first.threshold rest.threshold by omega)]
      · rw [ite_eq_right h]
        change Machine.runUnits fuel us (linkState w d first.next) = _
        rw [rest.run fuel w]
        simp only [show (fuel < max first.threshold rest.threshold) ↔ fuel < rest.threshold by omega]⟩

/-- With equal thresholds even exhaustion agrees. At and above the threshold
compare the complete state, including the queue and allocation regions. -/
def compare? (s : State World.probe) (us vs : List LinkedUnit) (nativeSpread := true) :
    Option (PLift (∀ w d fuel, Machine.runUnits fuel us (linkState w d s) =
      Machine.runUnits fuel vs (linkState w d s))) := do
  let left ← prefixBudget? s us nativeSpread
  let right ← prefixBudget? s vs nativeSpread
  if matchBudget : left.threshold = right.threshold then
    let ⟨same⟩ ← StateMatch.probe left.next right.next
    return ⟨by
      intro w d fuel
      rw [left.run, right.run, matchBudget, same]⟩
  else none

end EsmSplit.Approaches.Operations.MachinePrefix

end
