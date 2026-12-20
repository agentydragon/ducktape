module

public import EsmSplit.CoreJS.IteratorConsumer
public import EsmSplit.CoreJS.OperationFuel

@[expose] public section

/-! Fuel monotonicity for iteration given monotone calls, bindings and loop bodies. -/

namespace CoreJS

variable {W : World}

theorem bindArrayElements_le {call call' : Call W}
    {bindField bindField' : BindingPattern → Val → M W Unit} (hCall : Call.le call call')
    (hBind : ∀ p v, bindField p v ⊑ bindField' p v) (elements : List (Option BindingPattern))
    (cursor : Option IteratorCursor) :
    bindArrayElements call bindField elements cursor ⊑
      bindArrayElements call' bindField' elements cursor := by
  induction elements generalizing cursor with
  | nil => exact M.le_refl _
  | cons p rest ih =>
    simp only [bindArrayElements]
    repeat'
      first
      | exact optionElim_le _ _ (fun cursor => iteratorStep_le hCall cursor _)
      | exact attempt_le (optionElim_le _ _ (fun p => hBind p _))
      | exact ih _
      | exact iteratorClose_le hCall _ _
      | mono_step

theorem bindArrayPattern_le {call call' : Call W}
    {bindField bindField' : BindingPattern → Val → M W Unit} (hCall : Call.le call call')
    (hBind : ∀ p v, bindField p v ⊑ bindField' p v) {n m : Nat} (hFuel : n ≤ m)
    (elements : List (Option BindingPattern)) (rest : Option BindingPattern) (v : Val) :
    bindArrayPattern call n bindField elements rest v ⊑
      bindArrayPattern call' m bindField' elements rest v := by
  unfold bindArrayPattern
  repeat'
    first
    | exact getIterator_le hCall _
    | exact bindArrayElements_le hCall hBind _ _
    | exact iteratorClose_le hCall _ _
    | exact optionElim_le _ _ (collectIterator_le hCall hFuel)
    | exact hBind _ _
    | mono_step

theorem loopIterator_le {call call' : Call W} {body body' : Val → M W Flow}
    (hCall : Call.le call call') (hBody : ∀ v, body v ⊑ body' v) {n m : Nat} (hFuel : n ≤ m)
    (cursor : IteratorCursor) :
    loopIterator call body n cursor ⊑ loopIterator call' body' m cursor := by
  induction n generalizing m cursor with
  | zero => exact M.le_outOfFuel _
  | succ n ih =>
    cases m with
    | zero => omega
    | succ m =>
      simp only [loopIterator]
      repeat'
        first
        | exact iteratorStep_le hCall _ _
        | exact attempt_le (hBody _)
        | exact ih (Nat.le_of_succ_le_succ hFuel) _
        | exact iteratorClose_le hCall _ _
        | mono_step

end CoreJS

end
