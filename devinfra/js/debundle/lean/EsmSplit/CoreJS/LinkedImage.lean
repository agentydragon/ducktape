module

public import EsmSplit.CoreJS.LinkedStep
public import EsmSplit.CoreJS.OrderedRows
public import EsmSplit.CoreJS.StateImage

public section

namespace CoreJS

variable {W : World}

theorem runUnits_img (n : Nat) :
    ∀ (us : List LinkedUnit) (X : State W → Prop) (s' : State W),
      (∃ s, X s ∧ runUnits n us s = .ok () s') ↔ us.foldl (fun X u => Img (unitStep n u) X) X s' :=
  Img.fold (runUnits n) (unitStep n) rfl (fun _ _ => rfl)

/-- The units of a list execute in order, propagating any abrupt result from the prefix. -/
theorem runUnits_append (fuel : Nat) (pre suffix : List LinkedUnit) :
    (runUnits fuel (pre ++ suffix) : M W Unit) =
      (runUnits fuel pre >>= fun _ => runUnits fuel suffix) :=
  OrderedRows.append (runUnits fuel) (execStmt fuel) (fun _ _ => rfl) rfl pre suffix

/-- A successful schedule preserves any state invariant preserved by each of
its units. -/
theorem runUnits_preserve {P : State W → Prop} (n : Nat) (units : List LinkedUnit)
    (keep : ∀ u ∈ units, ∀ s t f, P s → unitStep n u s = .ok f t → P t)
    {s t : State W} (hs : P s) (run : runUnits n units s = .ok () t) : P t := by
  have reached := (runUnits_img n units P t).mp ⟨s, hs, run⟩
  exact Img.fold_preserves (unitStep n) units (fun _ => id) keep t reached

/-- A unit can cross a block after a prefix establishes the condition for each successive swap. -/
theorem runUnits_pivot (n : Nat) (pre crossed suffix : List LinkedUnit) (pivot : LinkedUnit)
    (P : State W → Prop) (s s' : State W) (hprefix : ∀ t, runUnits n pre s = .ok () t → P t)
    (hkeep : ∀ u ∈ crossed, ∀ t t' f, P t → unitStep n u t = .ok f t' → P t')
    (hcomm :
      ∀ u ∈ crossed,
        CommuteOn P (unitStep n pivot) (unitStep n u) ∧
          CommuteOn P (unitStep n u) (unitStep n pivot)) :
    runUnits n (pre ++ [pivot] ++ crossed ++ suffix) s = .ok () s' ↔
      runUnits n (pre ++ crossed ++ [pivot] ++ suffix) s = .ok () s' := by
  let step (X : State W → Prop) (u : LinkedUnit) := Img (unitStep n u) X
  have hrun (us : List LinkedUnit) (t : State W) :
    runUnits n us s = .ok () t ↔ us.foldl step (· = s) t := by
    rw [← runUnits_img]
    exact ⟨fun h => ⟨s, rfl, h⟩, fun ⟨_, rfl, h⟩ => h⟩
  rw [hrun, hrun]
  simp only [List.foldl_append, List.foldl_cons, List.foldl_nil]
  rw [Img.cross (unitStep n) pivot crossed _ _ (fun t ht => hprefix t ((hrun pre t).2 ht)) hkeep hcomm]

end CoreJS

end
