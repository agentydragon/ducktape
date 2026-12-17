module

public import Operations.MachineIntrinsicBudget
public import Operations.MachineSchedule

public section

namespace EsmSplit.Approaches.Operations.MachineCapture

open CoreJS CoreJS.LinkedBehavior

private structure PairBudget (ps : List HostPromise) (s : State World.probe) (a b : LinkedUnit) where
  threshold : Nat
  next : State World.probe
  run : ∀ fuel w, HostPromise.Worlds ps w → ∀ d,
    Machine.runUnits fuel [a,b] (linkState w d s) =
      if fuel < threshold then .fuel else .ok () (linkState w d next)

private def pair {ps : List HostPromise} {s : State World.probe} {a b : LinkedUnit}
    (left : MachineDeclaration.BudgetFor (HostPromise.Worlds ps) s a)
    (right : MachineDeclaration.BudgetFor (HostPromise.Worlds ps) left.next b) :
    PairBudget ps s a b :=
  ⟨max left.threshold right.threshold, right.next, by
    intro fuel w hw d
    rw [MachinePrefix.runCons a [b] (left.run fuel w hw d)]
    by_cases short : fuel < left.threshold
    · rw [ite_eq_left short, ite_eq_left (show fuel < max left.threshold right.threshold by omega)]
    · rw [ite_eq_right short, MachinePrefix.runCons b [] (right.run fuel w hw d)]
      by_cases late : fuel < right.threshold
      · rw [ite_eq_left late, ite_eq_left (show fuel < max left.threshold right.threshold by omega)]
      · rw [ite_eq_right late, ite_eq_right (show ¬ fuel < max left.threshold right.threshold by omega)]
        rfl⟩

private def marker? (ps : List HostPromise) (s : State World.probe) (id : Nat)
    (env : Env) (x : Name) (n : Float) :
    Option (MachineDeclaration.BudgetFor (HostPromise.Worlds ps) s (id, .decl .const x (.num n), env)) := do
  let budget ← MachineDeclaration.scalar? s (id, .decl .const x (.num n), env)
  return ⟨budget.threshold, budget.next, fun fuel w _ => budget.run fuel w trivial⟩

private def budgets? (ps : List HostPromise) (s : State World.probe) :
    (a b : LinkedUnit) → Option (PairBudget ps s a b)
  | (id, .decl .const x (.num n), env), (other, .decl .var y e, scope) => do
    let marker ← marker? ps s id env x n
    let capture ← MachineIntrinsicBudget.capture? ps marker.next other scope y e
    let some dest := env.vars.lookup x | none
    guard (dest != capture.dest)
    return pair marker capture.budget
  | (other, .decl .var y e, scope), (id, .decl .const x (.num n), env) => do
    let capture ← MachineIntrinsicBudget.capture? ps s other scope y e
    let some dest := env.vars.lookup x | none
    guard (dest != capture.dest)
    let marker ← marker? ps capture.budget.next id env x n
    return pair capture.budget marker
  | _, _ => none

/-- Compare both executions, including the state handed to the ordered
suffix. Each statement receives the original fuel, so a prefix stops
below the maximum of its two costs. -/
def compare? (ps : List HostPromise) (s : State World.probe) :
    (us vs : List LinkedUnit) → Option (PLift (∀ w, HostPromise.Worlds ps w → ∀ d n,
      Machine.runUnits (n+2) us (linkState w d s) =
      Machine.runUnits (n+2) vs (linkState w d s)))
  | [a,b], vs => do
    let left ← budgets? ps s a b
    let right ← budgets? ps s b a
    let ⟨ordered⟩ ← (MachineExchange.checkOrdered [b,a] vs).toOption
    let .isTrue cost := (inferInstance : Decidable (left.threshold = right.threshold)) | none
    let ⟨same⟩ ← StateMatch.probe left.next right.next
    return ⟨by
      intro w hw d n
      rw [← ordered.runs w n, left.run _ w hw d, right.run _ w hw d, cost, same]⟩
  | _, _ => none

end EsmSplit.Approaches.Operations.MachineCapture

end
