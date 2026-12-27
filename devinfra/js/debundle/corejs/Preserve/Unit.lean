module

public import CoreJS.Preserve.Machine

public section

/-! # What a top-level statement keeps -/

namespace CoreJS.Machine

variable {W : World} {V : Nat → Prop} {n : Nat} {u : LinkedUnit} {us : List LinkedUnit} {s t : State W}

/-- A completed statement whose names and allocations are visible: what it can reach stays visible, and `Step` says
what it kept. -/
theorem runUnit_kept (zero : V 0) (own : V (u.id + 1)) (env : Visible V u.env) (closed : Closed V s)
    (ran : runUnits n [u] s = .ok () t) :
    Closed V t ∧ Step V { s with region := u.id + 1 } { t with region := u.id + 1 } := by
  obtain ⟨_, _, first, rest⟩ := bind_ok ran
  cases rest
  obtain ⟨mid, done, rfl⟩ := inRegion_ok_state first
  have kept := (execStmt.keeps (s := u.stmt) zero (Nat.le_refl n) env { s with region := u.id + 1 }
    ⟨⟨closed.handed, closed.objs, closed.cells⟩, own⟩).2
  rw [show execStmt n u.env u.stmt { s with region := u.id + 1 } = .ok _ mid from done] at kept
  obtain ⟨_, inv, step⟩ := kept
  exact ⟨⟨inv.handed, inv.objs, inv.cells⟩, step.heap, step.cells, rfl, step.writable, step.layout.rows, step.layout.bindings⟩

/-- Any statement keeps every binding's existence and mutability, and the size of every row except its own. A callback
can rewrite reachable values, but allocation always goes to the running statement's region. -/
theorem runUnit_layout (ran : runUnits n [u] s = .ok () t) : SameLayout { s with region := u.id + 1 } t := by
  have layout := (runUnit_kept (V := fun _ => True) trivial trivial (.all _) (Inv.all s).toClosed ran).2.layout
  exact ⟨layout.rows, layout.bindings⟩

theorem runUnits_writable {a : Addr} (ran : runUnits n us s = .ok () t) (initial : Writable s a) : Writable t a := by
  induction us generalizing s with
  | nil => cases ran; exact initial
  | cons u us ih =>
    obtain ⟨_, mid, first, rest⟩ := bind_ok ran
    have unit : runUnits n [u] s = .ok () mid := by
      change (inRegion u.id (execStmt n u.env u.stmt) >>= fun _ => pure ()) s = _
      rw [M.bind_apply, first]
      rfl
    exact ih rest
      ((runUnit_kept (V := fun _ => True) trivial trivial (.all _) (Inv.all s).toClosed unit).2.writable a initial)

end CoreJS.Machine

end
