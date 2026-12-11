module

public import EsmSplit.CoreJS.HoistedFunctionLink

@[expose] public section

namespace CoreJS.IndexedPrototypeWrite

/-- Both declaration evaluation steps are inert after linking. Moving the
third unit before both declarations preserves its result (including abrupt
completion) at every fuel bound. -/
theorem runUnits_move_before_declarations {w : World} (fuel a b : Nat) (f g : Func)
    (envF envG : Env) (pivot : LinkedUnit) (tail : List LinkedUnit) (s : State w) :
    runUnits fuel ((a, .funDecl f, envF) :: (b, .funDecl g, envG) :: pivot :: tail) s =
      runUnits fuel (pivot :: (a, .funDecl f, envF) :: (b, .funDecl g, envG) :: tail) s := by
  calc
    _ = runUnits fuel ((a, .funDecl f, envF) :: pivot :: (b, .funDecl g, envG) :: tail) s := by
      change
        ((unitStep fuel (a, .funDecl f, envF) >>= fun _ =>
              runUnits fuel ((b, .funDecl g, envG) :: pivot :: tail))
            s) =
          ((unitStep fuel (a, .funDecl f, envF) >>= fun _ =>
              runUnits fuel (pivot :: (b, .funDecl g, envG) :: tail))
            s)
      simp only [M.bind_apply]
      cases unitStep (W := w) fuel (a, .funDecl f, envF) s with
      | ok _ after =>
        exact
          HoistedFunctionLink.runUnits_inert_adjacent fuel (b, .funDecl g, envG) pivot tail after
            rfl
      | _ => rfl
    _ = _ :=
      HoistedFunctionLink.runUnits_inert_adjacent fuel (a, .funDecl f, envF) pivot
        ((b, .funDecl g, envG) :: tail) s rfl

end CoreJS.IndexedPrototypeWrite

end
