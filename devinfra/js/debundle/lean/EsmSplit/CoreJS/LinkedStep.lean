module

public import EsmSplit.CoreJS.Eval

@[expose] public section

namespace CoreJS

variable {W : World}

/-- Run one linked unit using its original identity and scope. -/
def unitStep (n : Nat) (u : LinkedUnit) : M W Flow :=
  runUnit n u.env u.id u.stmt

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
