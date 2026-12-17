module

public import Operations.MachineIntrinsicBudget
public import Operations.MachineSchedule

public section

namespace EsmSplit.Approaches.Operations.MachineCapture

open CoreJS CoreJS.LinkedBehavior

structure PairBudget (ps : List HostPromise) (s : State World.probe) (a b : LinkedUnit) where
  threshold : Nat
  next : State World.probe
  run : ∀ fuel w, HostPromise.Worlds ps w → ∀ d,
    Machine.runUnits fuel [a,b] (linkState w d s) =
      if fuel < threshold then .fuel else .ok () (linkState w d next)

@[expose] def pair {ps : List HostPromise} {s : State World.probe} {a b : LinkedUnit}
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
    (env : Env) (x : Name) (e : Expr) :
    Option (MachineDeclaration.BudgetFor (HostPromise.Worlds ps) s (id, .decl .const x e, env)) := do
  let budget ← MachineDeclaration.scalar? s (id, .decl .const x e, env)
  return ⟨budget.threshold, budget.next, fun fuel w _ => budget.run fuel w trivial⟩

/-- The descriptor and target cells from the capture-first execution.
The recursive evaluator can reuse this witness without resolving the read again. -/
inductive First (ps : List HostPromise) (s : State World.probe) : LinkedUnit → LinkedUnit → Prop where
  | read {i j : Nat} {env scope : Env} {x y : Name} {kind : DeclKind} {e : Expr} {rhs : Expr} {value : Val} {dest : Addr}
      (capture : MachineIntrinsicBudget.Capture ps s i env x e kind)
      (literal : rhs.literalValue? = some value) (marker : scope.vars.lookup y = some dest) (apart : capture.dest ≠ dest) :
      First ps s (i, .decl kind x e, env) (j, .decl .const y rhs, scope)

/-- Both orders must reach the same store at exactly the same machine budget.
Check the second read in the store after the marker. -/
private def captureFirst? (allowMarker : DeclKind → Expr → Bool) (ps : List HostPromise) (s : State World.probe) :
    (a b : LinkedUnit) → Option (PLift (First ps s a b ∧ ∀ w, HostPromise.Worlds ps w → ∀ d n,
      Machine.runUnits (n+2) [a,b] (linkState w d s) = Machine.runUnits (n+2) [b,a] (linkState w d s)))
  | (i, .decl kind x e, env), (j, .decl .const y rhs, scope) => do
    guard (allowMarker kind rhs)
    let ⟨_, literal⟩ ← rhs.literalValue?.attach
    let capture ← MachineIntrinsicBudget.capture? ps s i env x e kind
    let some dest := (scope.vars.lookup y).attach | none
    let .isTrue apart := (inferInstance : Decidable (capture.dest ≠ dest.val)) | none
    let afterCapture ← marker? ps capture.budget.next j scope y rhs
    let marker ← marker? ps s j scope y rhs
    let afterMarker ← MachineIntrinsicBudget.capture? ps marker.next i env x e kind
    guard (dest.val != afterMarker.dest)
    let left := pair capture.budget afterCapture
    let right := pair marker afterMarker.budget
    let .isTrue cost := (inferInstance : Decidable (left.threshold = right.threshold)) | none
    let ⟨same⟩ ← StateMatch.probe left.next right.next
    return ⟨⟨.read capture literal dest.property apart, fun w hw d n => by
      rw [left.run _ w hw d, right.run _ w hw d, cost, same]⟩⟩
  | _, _ => none

structure Comparison (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) : Prop where
  rows : ∃ a b, us = [a,b] ∧ (First ps s a b ∨ First ps s b a) ∧ SameUnits [b,a] vs
  machine : ∀ w, HostPromise.Worlds ps w → ∀ d n,
    Machine.runUnits (n+2) us (linkState w d s) = Machine.runUnits (n+2) vs (linkState w d s)

def comparedWith? (allowMarker : DeclKind → Expr → Bool) (ps : List HostPromise) (s : State World.probe) :
    (us vs : List LinkedUnit) → Option (PLift (Comparison ps s us vs))
  | [a,b], vs => do
    let ⟨⟨seen, swapped⟩⟩ ← (show Option (PLift ((First ps s a b ∨ First ps s b a) ∧
        ∀ w, HostPromise.Worlds ps w → ∀ d n, Machine.runUnits (n+2) [a,b] (linkState w d s) =
          Machine.runUnits (n+2) [b,a] (linkState w d s))) from do
      if let some ⟨⟨first, ran⟩⟩ := captureFirst? allowMarker ps s a b then return ⟨⟨Or.inl first, ran⟩⟩
      let ⟨⟨back, ran⟩⟩ ← captureFirst? allowMarker ps s b a
      return ⟨⟨Or.inr back, fun w hw d n => (ran w hw d n).symm⟩⟩)
    let ⟨ordered⟩ ← (MachineExchange.checkOrdered [b,a] vs).toOption
    return ⟨⟨⟨a, b, rfl, seen, ordered.same⟩, fun w hw d n =>
      (swapped w hw d n).trans (congrFun (ordered.runs w n) _)⟩⟩
  | _, _ => none

/-- The original capture route admits a numeric marker. -/
def compared? := comparedWith? (fun k e => k == .var && (e matches .num _))

/-- Startup requires only the machine half of the comparison. -/
def compare? (ps : List HostPromise) (s : State World.probe) (us vs : List LinkedUnit) :
    Option (PLift (∀ w, HostPromise.Worlds ps w → ∀ d n,
      Machine.runUnits (n+2) us (linkState w d s) = Machine.runUnits (n+2) vs (linkState w d s))) :=
  (compared? ps s us vs).map fun h => ⟨h.down.machine⟩

end EsmSplit.Approaches.Operations.MachineCapture

end
