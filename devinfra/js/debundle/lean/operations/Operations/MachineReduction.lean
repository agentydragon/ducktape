module

public import EsmSplit.CoreJS.Machine
public import EsmSplit.CoreJS.RegionLocal

public section

namespace EsmSplit.Approaches.Operations.MachineReduction

open CoreJS CoreJS.Machine CoreJS.LinkedBehavior

variable {w : World} {s t : State w} {peer : Nat}

/-- A local peer can replace its region. This also permits entering the
other allocation region, which changes neither store. -/
structure Stable {v : World} (peer : Nat) (s : State w) (t : State v) : Prop where
  cells : ∀ a : Addr, a.region ≠ peer+1 → t.cellAt a = s.cellAt a
  heap : ∀ a : Addr, a.region ≠ peer+1 → t.objAt a = s.objAt a

/-- Replace one statement with a local action at the reached prefix.
Agreement outside the peer's region lets the same action serve in either
order, even when the statement itself reads external descriptors. -/
structure Reduction (peer : Nat) (s : State w) (n : Nat) (u : LinkedUnit) where
  action : M w Flow
  frame : Local (u.id+1) (fun c => c.region ≠ peer+1) action
  same : ∀ t : State w, Stable peer s t → Machine.execStmt (n+8) u.env u.stmt t = action t

variable {a b : LinkedUnit} {n : Nat}

private theorem stableAfter {m : M w Flow} {R : Addr → Prop}
    (frame : Local (peer+1) R m) {f : Flow} (ok : CoreJS.inRegion peer m s = .ok f t) :
    Stable peer s t := by
  obtain ⟨u, ran, rfl⟩ := inRegion_ok_state ok
  obtain ⟨H, C, rfl, _⟩ := frame _ _ _ _ (Sees.refl rfl) ran
  constructor
  · intro addr outside
    exact (State.cellAt_put {s with region := peer+1} (peer+1) H C addr).trans
      (ite_eq_right outside)
  · intro addr outside
    exact (State.objAt_put {s with region := peer+1} (peer+1) H C addr).trans
      (ite_eq_right outside)

private theorem Reduction.actual (red : Reduction peer s n a) (stable : Stable peer s t)
    {f : Flow} {u : State w} (ok : CoreJS.inRegion a.id red.action t = .ok f u) :
    CoreJS.inRegion a.id (Machine.execStmt (n+8) a.env a.stmt) t = .ok f u := by
  obtain ⟨v, ran, rfl⟩ := inRegion_ok_state ok
  apply inRegion_of
  rw [red.same {t with region := a.id+1} ⟨stable.cells, stable.heap⟩, ran]

theorem commute (left : Reduction b.id s n a) (right : Reduction a.id s n b)
    (diff : a.id ≠ b.id) {x y : Flow} {u : State w}
    (first : CoreJS.inRegion a.id left.action s = .ok x t)
    (second : CoreJS.inRegion b.id right.action t = .ok y u) :
    Machine.runUnits (n+8) [a,b] s = Machine.runUnits (n+8) [b,a] s := by
  obtain ⟨v, first', second'⟩ :=
    local_inRegion_commute diff left.frame right.frame (fun _ h => h) (fun _ h => h) s t u x y first second
  have one := left.actual ⟨fun _ _ => rfl, fun _ _ => rfl⟩ first
  have two := right.actual (stableAfter left.frame first) second
  have one' := right.actual ⟨fun _ _ => rfl, fun _ _ => rfl⟩ first'
  have two' := left.actual (stableAfter right.frame first') second'
  obtain ⟨_, _, _⟩ := a
  obtain ⟨_, _, _⟩ := b
  simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt] at one two one' two'
  simp only [Machine.runUnits, M.bind_apply, one, two, one', two']

end EsmSplit.Approaches.Operations.MachineReduction

end
