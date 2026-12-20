module

public import Operations.Diagnostics.Refusal
public import Operations.Request.Operation
public import EsmSplit.CoreJS.Strength

public section

namespace EsmSplit.Approaches.Operations

open CoreJS.LinkedBehavior

/-- What the check of an accepted move or batch established against the
original, and its moves. -/
abbrev Level :=
  Strength × List MoveOperation

/-- `step`, also recording each accepted operation's `Level` (`none` for a
rename, which changes no layout). -/
@[expose] def leveled {σ : Type} (strength : σ → Strength) (step : σ → Operation → Except Refusal σ) :
    σ × Array (Option Level) → Operation → Except Refusal (σ × Array (Option Level)) :=
  fun (state, levels) operation => do
    let next ← step state operation
    return (next, levels.push (if operation matches .rename .. then none else some (strength next, operation.moveOps)))

/-- Numbers (from 1) of the operations among `count` that were not refused. -/
@[expose] def acceptedNumbers (count : Nat) (refused : List LogRefusal) : List Nat :=
  (List.range count).filterMap fun i => if refused.any (·.operation == i + 1) then none else some (i + 1)

/-- Apply `step` to each operation in order. A refusal names its operation
(from 1) and refuses the whole log. -/
@[expose] def applyAll {σ α : Type} (step : σ → α → Except Refusal σ) (init : σ) (operations : List α) :
    Except LogRefusal σ :=
  operations.zipIdx.foldlM (init := init) fun state (operation, i) =>
    (step state operation).mapError fun refusal => { operation := i + 1, refusal }

theorem applyAll_nil {σ α : Type} (step : σ → α → Except Refusal σ) (initial : σ) :
    applyAll step initial [] = .ok initial := by
  simp [applyAll, pure, Except.pure]

theorem applyAll_snoc {σ α : Type} {step : σ → α → Except Refusal σ}
    {initial state next : σ} {ops : List α} {op : α}
    (prior : applyAll step initial ops = .ok state) (accepted : step state op = .ok next) :
    applyAll step initial (ops ++ [op]) = .ok next := by
  unfold applyAll at prior ⊢
  rw [List.zipIdx_append, List.foldlM_append, prior]
  simp [List.zipIdx_cons, accepted, Except.mapError, bind, Except.bind, pure, Except.pure]

/-- Apply `step` to each operation in order, skipping refused ones. A refusal
leaves the state as it was, so the result is the state `applyAll` reaches on
the log without the refused operations. Each refusal is returned with its
operation's number (from 1). -/
@[expose] def applyKeepGoing {σ α : Type} (step : σ → α → Except Refusal σ) (init : σ) (operations : List α) :
    σ × List LogRefusal :=
  let (state, refused) := operations.zipIdx.foldl (init := (init, #[])) fun (state, refused) (operation, i) =>
    match step state operation with
    | .ok next => (next, refused)
    | .error refusal => (state, refused.push { operation := i + 1, refusal })
  (state, refused.toList)

/-- Select exactly the one-based positions reported by the request-file CLI.
Identical requests may be refused and accepted at different positions. -/
@[expose] def acceptedOperations (ops : List α) (refused : List LogRefusal) : List α :=
  (acceptedNumbers ops.length refused).filterMap fun n => ops[n - 1]?

/-- Appending a refusal preserves the entire accumulated state, including
the installed layout, its live cells and the levels recorded so far. -/
theorem applyKeepGoing_append (step : σ → α → Except Refusal σ) (init : σ) (ops : List α) (op : α) :
    applyKeepGoing step init (ops ++ [op]) =
      let (state, refused) := applyKeepGoing step init ops
      match step state op with
      | .ok next => (next, refused)
      | .error why => (state, refused ++ [⟨ops.length + 1, why⟩]) := by
  unfold applyKeepGoing
  rw [List.zipIdx_append, List.foldl_append]
  generalize List.foldl _ _ ops.zipIdx = acc
  obtain ⟨state, refused⟩ := acc
  cases h : step state op <;> simp [List.zipIdx_cons, h]

private theorem filterMap_eq_on {xs : List α} {f g : α → Option β}
    (same : ∀ x ∈ xs, f x = g x) : xs.filterMap f = xs.filterMap g := by
  induction xs with
  | nil => rfl
  | cons x xs ih =>
    rw [List.filterMap_cons, List.filterMap_cons, same x (by simp), ih (fun y hy => same y (by simp [hy]))]

private theorem acceptedOperations_append (ops : List α) (op : α) (rs : List LogRefusal) :
    acceptedOperations (ops ++ [op]) rs = acceptedOperations ops rs ++
      (if rs.any (·.operation == ops.length + 1) then [] else [op]) := by
  simp only [acceptedOperations, acceptedNumbers, List.length_append, List.length_singleton,
    List.range_succ, List.filterMap_append]
  congr 1
  · apply filterMap_eq_on
    intro i hi
    obtain ⟨j, hj, h⟩ := List.mem_filterMap.mp hi
    have lt := List.mem_range.mp hj
    split at h <;> cases h
    exact List.getElem?_append_left lt
  · split <;> simp_all

private theorem acceptedOperations_refusal (ops : List α) (rs : List LogRefusal) (why : Refusal) :
    acceptedOperations ops (rs ++ [⟨ops.length + 1, why⟩]) = acceptedOperations ops rs := by
  unfold acceptedOperations acceptedNumbers
  congr 1
  apply filterMap_eq_on
  intro i hi
  have lt := List.mem_range.mp hi
  simp [List.any_append, Nat.ne_of_gt lt]

/-- Strict replay at the reported positions recovers the whole state.
This also applies when the CLI pairs its graph with the accumulated levels. -/
theorem applyKeepGoing_replay {step : σ → α → Except Refusal σ} {init final : σ}
    {ops : List α} {refused : List LogRefusal}
    (run : applyKeepGoing step init ops = (final, refused)) :
    applyAll step init (acceptedOperations ops refused) = .ok final := by
  suffices (∀ r ∈ refused, r.operation ≤ ops.length) ∧
      applyAll step init (acceptedOperations ops refused) = .ok final from this.2
  rw [← List.reverse_reverse ops] at run ⊢
  generalize ops.reverse = rev at run ⊢
  induction rev generalizing final refused with
  | nil =>
    cases run
    exact ⟨by simp, rfl⟩
  | cons op rev ih =>
    rw [List.reverse_cons] at run ⊢
    rw [applyKeepGoing_append] at run
    generalize prev : applyKeepGoing step init rev.reverse = result at run
    obtain ⟨state, rs⟩ := result
    obtain ⟨bounds, replay⟩ := ih prev
    cases h : step state op with
    | error why =>
      simp only [h, Prod.mk.injEq] at run
      obtain ⟨hf, hr⟩ := run
      subst final refused
      constructor
      · simp only [List.mem_append, List.mem_singleton, List.length_append, List.length_singleton]
        rintro r (hr | rfl)
        · exact Nat.le_succ_of_le (bounds r hr)
        · exact Nat.le_refl _
      · rw [acceptedOperations_append, acceptedOperations_refusal]
        simpa [List.any_append] using replay
    | ok next =>
      simp only [h, Prod.mk.injEq] at run
      obtain ⟨hf, hr⟩ := run
      subst final refused
      rw [List.length_append, List.length_singleton]
      refine ⟨fun r hr => Nat.le_succ_of_le (bounds r hr), ?_⟩
      have fresh : rs.any (·.operation == rev.reverse.length + 1) = false := by
        simp only [List.any_eq_false, beq_iff_eq]
        exact fun r hr => Nat.ne_of_lt (Nat.lt_succ_of_le (bounds r hr))
      simp only [acceptedOperations_append, fresh, Bool.false_eq_true, ↓reduceIte]
      unfold applyAll at replay ⊢
      rw [List.zipIdx_append, List.foldlM_append, replay]
      simp [List.zipIdx_cons, h, Except.mapError, bind, Except.bind, pure, Except.pure]

end EsmSplit.Approaches.Operations

end
