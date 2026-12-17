module

public import EsmSplit.CoreJS.LinkedStep
public import EsmSplit.CoreJS.StateImage

public section

namespace CoreJS

variable {W : World}

theorem runUnits_img (n : Nat) :
    ∀ (us : List LinkedUnit) (X : State W → Prop) (s' : State W),
      (∃ s, X s ∧ runUnits n us s = .ok () s') ↔ us.foldl (fun X u => Img (unitStep n u) X) X s' :=
  Img.fold (runUnits n) (unitStep n) rfl (fun _ _ => rfl)

end CoreJS

end
