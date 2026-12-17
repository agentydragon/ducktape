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

end CoreJS

end
