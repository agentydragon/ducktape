module

public import EsmSplit.CoreJS.Eval

@[expose] public section

namespace CoreJS

variable {W : World}

/-- Run one linked unit using its original identity and scope. -/
def unitStep (n : Nat) (u : LinkedUnit) : M W Flow :=
  runUnit n u.env u.id u.stmt

/-- At each fuel the unit either exhausts in every reachable state, or
completes after every eligible prefix. -/
def UniformUnit (start : (w : World) → Display → State w) (u : LinkedUnit)
    (eligible : List LinkedUnit → Prop := fun _ => True) : Prop :=
  ∀ w n,
    (∀ display pre (s : State w), runUnits n pre (start w display) = .ok () s →
      unitStep n u s = .fuel) ∨
    (∀ display pre (s : State w), runUnits n pre (start w display) = .ok () s →
      eligible pre → ∃ f t, unitStep n u s = .ok f t)

theorem runUnits_cons_apply (n : Nat) (u : LinkedUnit) (us : List LinkedUnit) (s : State W) :
    runUnits n (u :: us) s =
      match unitStep n u s with
      | .ok _ t => runUnits n us t
      | .throw v t => .throw v t
      | .unknown why t => .unknown why t
      | .fuel => .fuel
      | .violated promise => .violated promise := by
  unfold unitStep
  rw [show runUnits n (u :: us) s = (runUnit n u.env u.id u.stmt >>= fun _ => runUnits n us) s
    from rfl, M.bind_apply]
  cases runUnit n u.env u.id u.stmt s <;> rfl

/-- Each linked row receives the original fuel. Its successor starts
in the reached state only if the first row finished normally. -/
theorem runUnits_atCost_cons {a : LinkedUnit} {tail : List LinkedUnit} {r m u : State W}
    {fuel first rest : Nat}
    (left : unitStep fuel a r = if fuel < first then .fuel else .ok .normal m)
    (right : runUnits fuel tail m = if fuel < rest then .fuel else .ok () u) :
    runUnits fuel (a :: tail) r =
      if fuel < max first rest then .fuel else .ok () u := by
  rw [runUnits_cons_apply, left]
  by_cases short : fuel < first
  · rw [ite_eq_left short, ite_eq_left (by omega)]
  rw [ite_eq_right short]
  change runUnits fuel tail m = _
  rw [right]
  by_cases low : fuel < rest
  · rw [ite_eq_left low, ite_eq_left (by omega)]
  · rw [ite_eq_right low, ite_eq_right (by omega)]

theorem runUnits_atCost_pair {a b : LinkedUnit} {r m u : State W} {fuel first second : Nat}
    (left : unitStep fuel a r = if fuel < first then .fuel else .ok .normal m)
    (right : unitStep fuel b m = if fuel < second then .fuel else .ok .normal u) :
    runUnits fuel [a,b] r =
      if fuel < max first second then .fuel else .ok () u := by
  apply runUnits_atCost_cons left
  rw [runUnits_cons_apply, right]
  by_cases low : fuel < second
  · rw [ite_eq_left low, ite_eq_left low]
  · rw [ite_eq_right low, ite_eq_right low]
    rfl

end CoreJS

end
